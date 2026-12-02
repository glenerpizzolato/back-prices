// Package alerts checks the watched items against the price source and warns
// on Discord when an item is found below its target price.
package alerts

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/glenerpizzolato/back-prices/internal/store"
	"github.com/glenerpizzolato/lib-core/notify"
)

const (
	// maxNotificationFields is the Discord limit per embed.
	maxNotificationFields = 25
	// maxNotificationChars keeps the fields under the Discord embed limit
	// (6000 characters per message), leaving room for title, description and
	// footer. It counts bytes, so it is conservative for UTF-8 text.
	maxNotificationChars = 5200
)

// concurrency caps how many items are checked at the same time, protecting the
// price source and the LLM from a burst.
const concurrency = 3

// CheckTimeout bounds one full run of the watch list check. It is a code
// constant, not an environment variable: the scheduler and the HTTP server both
// depend on the same value, and a deploy-time knob would only let them drift.
const CheckTimeout = 240 * time.Second

// Offer is one price found by the source for an item.
type Offer struct {
	Description string
	Price       float64
	Market      string
	Unit        string
	Address     string
	DistanceKm  float64
	Latitude    float64
	Longitude   float64
}

// PriceSource searches the offers of one item. The token is passed on every
// call and never stored.
type PriceSource interface {
	SearchOffers(ctx context.Context, token, item string) ([]Offer, error)
}

// OfferFilter decides which offers are valid for an item, based on the
// observations of the watch item (size, cut, brand...).
type OfferFilter interface {
	Filter(ctx context.Context, item, observations string, offers []Offer) ([]Offer, error)
}

// Notifier is the slice of the Discord notifier the checker needs.
type Notifier interface {
	SendAsync(notification notify.Notification)
	Enabled() bool
}

// ItemStore is the slice of the watch item store the checker needs.
type ItemStore interface {
	ListActive(ctx context.Context) ([]store.WatchItem, error)
	MarkChecked(ctx context.Context, id int64, price *float64, belowTarget bool) error
}

// Alert is one item found below its target price in a run.
type Alert struct {
	Item        string  `json:"item"`
	Emoji       string  `json:"emoji,omitempty"`
	Description string  `json:"description,omitempty"`
	TargetPrice float64 `json:"target_price"`
	FoundPrice  float64 `json:"found_price"`
	Market      string  `json:"market,omitempty"`
	Address     string  `json:"address,omitempty"`
	DistanceKm  float64 `json:"distance_km,omitempty"`
	Latitude    float64 `json:"latitude,omitempty"`
	Longitude   float64 `json:"longitude,omitempty"`
}

// Failure is one item that could not be checked in a run.
type Failure struct {
	Item  string `json:"item"`
	Error string `json:"error"`
}

// Report is the result of one run over every active watch item.
type Report struct {
	Checked  int       `json:"checked"`
	Alerts   []Alert   `json:"alerts"`
	Failures []Failure `json:"failures"`
	Notified bool      `json:"notified"`
}

// itemResult is the outcome of one item, kept in the item order.
type itemResult struct {
	alert   *Alert
	failure *Failure
}

// Checker runs the watch list against the price source.
type Checker struct {
	items    ItemStore
	prices   PriceSource
	filter   OfferFilter
	notifier Notifier
}

func NewChecker(items ItemStore, prices PriceSource, filter OfferFilter, notifier Notifier) *Checker {
	return &Checker{items: items, prices: prices, filter: filter, notifier: notifier}
}

// Check evaluates every active item, updates the per-item state and sends one
// summary notification with the items found below the target.
func (c *Checker) Check(ctx context.Context, token string) (Report, error) {
	start := time.Now()

	items, err := c.items.ListActive(ctx)
	if err != nil {
		return Report{}, err
	}

	slog.Default().Info("watch list check started", "items", len(items))

	report := Report{Checked: len(items), Alerts: []Alert{}, Failures: []Failure{}}
	results := make([]itemResult, len(items))

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup

	for index, item := range items {
		wg.Add(1)
		go func(index int, item store.WatchItem) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			alert, failure := c.checkItem(ctx, token, item)
			results[index] = itemResult{alert: alert, failure: failure}
		}(index, item)
	}
	wg.Wait()

	// Results are collected in the item order, so the report is stable even
	// with concurrent checks.
	for _, result := range results {
		if result.alert != nil {
			report.Alerts = append(report.Alerts, *result.alert)
		}
		if result.failure != nil {
			report.Failures = append(report.Failures, *result.failure)
		}
	}

	if len(report.Alerts) > 0 {
		report.Notified = c.notifier.Enabled()
		c.notify(report)
	}

	slog.Default().Info("watch list check finished",
		"items", report.Checked,
		"alerts", len(report.Alerts),
		"failures", len(report.Failures),
		"notified", report.Notified,
		"duration_ms", time.Since(start).Milliseconds(),
	)
	return report, nil
}

// checkItem runs one item end to end: source, filter, comparison and state.
func (c *Checker) checkItem(ctx context.Context, token string, item store.WatchItem) (*Alert, *Failure) {
	start := time.Now()
	logger := slog.Default().With("item", item.Item)

	fail := func(err error) (*Alert, *Failure) {
		logger.Warn("watch item check failed", "error", err)
		return nil, &Failure{Item: item.Item, Error: err.Error()}
	}

	logger.Info("checking watch item",
		"target_price", item.Price,
		"observations", item.Observations,
	)

	searchStart := time.Now()
	offers, err := c.prices.SearchOffers(ctx, token, item.Item)
	if err != nil {
		return fail(fmt.Errorf("search offers: %w", err))
	}
	fetched := len(offers)

	fetchedAttrs := []any{"offers", fetched, "duration_ms", time.Since(searchStart).Milliseconds()}
	if cheapest, ok := cheapestOffer(offers); ok {
		fetchedAttrs = append(fetchedAttrs,
			"cheapest_price", cheapest.Price,
			"cheapest_description", cheapest.Description,
			"cheapest_market", cheapest.Market,
		)
	}
	logger.Info("offers fetched", fetchedAttrs...)

	filterStart := time.Now()
	offers, err = c.filter.Filter(ctx, item.Item, item.Observations, offers)
	if err != nil {
		// Unfiltered offers could alert on the wrong product (700 g instead of
		// 1 kg, with bone instead of boneless), so the item is skipped.
		return fail(fmt.Errorf("filter offers: %w", err))
	}
	logger.Info("offers filtered",
		"offers_in", fetched,
		"offers_kept", len(offers),
		"duration_ms", time.Since(filterStart).Milliseconds(),
	)

	cheapest, found := cheapestOffer(offers)
	if !found {
		if err := c.items.MarkChecked(ctx, item.ID, nil, false); err != nil {
			return fail(err)
		}
		logger.Info("watch item checked",
			"valid_offers", 0,
			"below_target", false,
			"alerted", false,
			"duration_ms", time.Since(start).Milliseconds(),
		)
		return nil, nil
	}

	belowTarget := cheapest.Price < item.Price
	alreadyAlerted := item.LastAlertedAt != nil
	if err := c.items.MarkChecked(ctx, item.ID, &cheapest.Price, belowTarget); err != nil {
		return fail(err)
	}

	alerted := belowTarget && !alreadyAlerted
	logger.Info("watch item checked",
		"valid_offers", len(offers),
		"cheapest_price", cheapest.Price,
		"cheapest_description", cheapest.Description,
		"cheapest_market", cheapest.Market,
		"target_price", item.Price,
		"below_target", belowTarget,
		"already_alerted", alreadyAlerted,
		"alerted", alerted,
		"duration_ms", time.Since(start).Milliseconds(),
	)

	if !alerted {
		return nil, nil
	}

	return &Alert{
		Item:        item.Item,
		Emoji:       item.Emoji,
		Description: cheapest.Description,
		TargetPrice: item.Price,
		FoundPrice:  cheapest.Price,
		Market:      cheapest.Market,
		Address:     cheapest.Address,
		DistanceKm:  cheapest.DistanceKm,
		Latitude:    cheapest.Latitude,
		Longitude:   cheapest.Longitude,
	}, nil
}

// notify sends the summary of the run. One embed for the whole run, never one
// per item, to keep the channel readable.
func (c *Checker) notify(report Report) {
	// One field per item, leaving room for the "Falhas" field and for the
	// "Outros" summary when the list does not fit the embed.
	limit := maxNotificationFields
	if len(report.Failures) > 0 {
		limit--
	}

	fields := make([]notify.Field, 0, limit+1)
	used := 0
	truncated := false

	for _, alert := range report.Alerts {
		if len(fields) == limit {
			truncated = true
			break
		}

		name, value := alertField(alert)
		cost := len(name) + len(value) + 2
		if used+cost > maxNotificationChars {
			truncated = true
			break
		}

		fields = append(fields, notify.Field{Name: name, Value: value})
		used += cost
	}

	if truncated {
		// The "Outros" field takes the place of the last item when the list
		// does not fit the embed.
		if len(fields) == limit {
			fields = fields[:len(fields)-1]
		}
		fields = append(fields, notify.Field{
			Name:  "Outros",
			Value: fmt.Sprintf("%d itens não listados", len(report.Alerts)-len(fields)),
		})
	}

	if len(report.Failures) > 0 {
		fields = append(fields, notify.Field{
			Name:  "Falhas",
			Value: strconv.Itoa(len(report.Failures)),
		})
	}

	c.notifier.SendAsync(notify.Notification{
		Title:       "Preço abaixo do alvo",
		Description: fmt.Sprintf("%d de %d itens abaixo do preço-alvo.", len(report.Alerts), report.Checked),
		Level:       notify.LevelWarning,
		Fields:      fields,
	})
}

// alertField builds the Discord field of one alert: the item name with its
// emoji, the product description, the price and the store location.
func alertField(alert Alert) (string, string) {
	name := alert.Item
	if alert.Emoji != "" {
		name = alert.Emoji + " " + alert.Item
	}

	lines := make([]string, 0, 4)
	if alert.Description != "" {
		lines = append(lines, "**"+alert.Description+"**")
	}
	lines = append(lines, fmt.Sprintf("R$ %s (alvo R$ %s)", formatBRL(alert.FoundPrice), formatBRL(alert.TargetPrice)))

	location := make([]string, 0, 3)
	if alert.Market != "" {
		location = append(location, alert.Market)
	}
	if alert.Address != "" {
		location = append(location, alert.Address)
	}
	if alert.DistanceKm > 0 {
		location = append(location, formatKm(alert.DistanceKm))
	}
	if len(location) > 0 {
		lines = append(lines, "📍 "+strings.Join(location, " • "))
	}

	if alert.Latitude != 0 && alert.Longitude != 0 {
		lines = append(lines, fmt.Sprintf(
			"🗺️ [%s](https://www.google.com/maps?q=%.6f,%.6f)",
			formatCoordinates(alert.Latitude, alert.Longitude), alert.Latitude, alert.Longitude,
		))
	}

	return name, strings.Join(lines, "\n")
}

func cheapestOffer(offers []Offer) (Offer, bool) {
	if len(offers) == 0 {
		return Offer{}, false
	}

	cheapest := offers[0]
	for _, offer := range offers[1:] {
		if offer.Price < cheapest.Price {
			cheapest = offer
		}
	}
	return cheapest, true
}

// formatBRL formats a price the way the alerts read: 24.9 -> "24,90".
func formatBRL(value float64) string {
	return strings.ReplaceAll(strconv.FormatFloat(value, 'f', 2, 64), ".", ",")
}

// formatKm formats the distance the way the alerts read: 2.78 -> "2,8 km".
func formatKm(value float64) string {
	return strings.ReplaceAll(strconv.FormatFloat(value, 'f', 1, 64), ".", ",") + " km"
}

// formatCoordinates keeps six decimals, enough for the storefront.
func formatCoordinates(latitude, longitude float64) string {
	return fmt.Sprintf("%.6f, %.6f", latitude, longitude)
}
