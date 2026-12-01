package alerts

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/glenerpizzolato/back-prices/internal/store"
	"github.com/glenerpizzolato/lib-core/notify"
)

type markCall struct {
	price       *float64
	belowTarget bool
}

type fakeStore struct {
	items []store.WatchItem
	err   error

	mu     sync.Mutex
	marked map[int64]markCall
}

func (f *fakeStore) ListActive(context.Context) ([]store.WatchItem, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.items, nil
}

func (f *fakeStore) MarkChecked(_ context.Context, id int64, price *float64, belowTarget bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.marked == nil {
		f.marked = make(map[int64]markCall)
	}
	f.marked[id] = markCall{price: price, belowTarget: belowTarget}
	return nil
}

type fakeSource struct {
	offers map[string][]Offer
	errs   map[string]error

	mu     sync.Mutex
	tokens []string
}

func (f *fakeSource) SearchOffers(_ context.Context, token, item string) ([]Offer, error) {
	f.mu.Lock()
	f.tokens = append(f.tokens, token)
	f.mu.Unlock()

	if err, ok := f.errs[item]; ok {
		return nil, err
	}
	return f.offers[item], nil
}

type filterCall struct {
	item         string
	observations string
	offers       int
}

type fakeFilter struct {
	err  error
	keep map[string][]Offer

	mu    sync.Mutex
	calls []filterCall
}

func (f *fakeFilter) Filter(_ context.Context, item, observations string, offers []Offer) ([]Offer, error) {
	f.mu.Lock()
	f.calls = append(f.calls, filterCall{item: item, observations: observations, offers: len(offers)})
	f.mu.Unlock()

	if f.err != nil {
		return nil, f.err
	}
	if kept, ok := f.keep[item]; ok {
		return kept, nil
	}
	return offers, nil
}

type fakeNotifier struct {
	enabled bool

	mu   sync.Mutex
	sent []notify.Notification
}

func (f *fakeNotifier) SendAsync(notification notify.Notification) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, notification)
}

func (f *fakeNotifier) Enabled() bool { return f.enabled }

func float(value float64) *float64 { return &value }

func TestCheckAlertsWhenPriceIsBelowTarget(t *testing.T) {
	store := &fakeStore{items: []store.WatchItem{
		{ID: 1, Item: "frango", Emoji: "🍗", Observations: "1 kg, sem dorsal", Price: 10},
	}}
	source := &fakeSource{offers: map[string][]Offer{
		"frango": {
			{Description: "frango 700g", Price: 9},
			{
				Description: "frango 1kg sem dorsal", Price: 8.5, Market: "Mercado A",
				Address: "RUA A, 10, Centro, Santiago/RS", DistanceKm: 1.2,
				Latitude: -29.1, Longitude: -54.8,
			},
		},
	}}
	filter := &fakeFilter{}
	notifier := &fakeNotifier{enabled: true}

	report, err := NewChecker(store, source, filter, notifier).Check(context.Background(), "token-1")
	if err != nil {
		t.Fatalf("check: %v", err)
	}

	if report.Checked != 1 || len(report.Alerts) != 1 || len(report.Failures) != 0 {
		t.Fatalf("report = %+v", report)
	}
	alert := report.Alerts[0]
	if alert.Item != "frango" || alert.Emoji != "🍗" || alert.Description != "frango 1kg sem dorsal" {
		t.Errorf("alert = %+v", alert)
	}
	if alert.FoundPrice != 8.5 || alert.TargetPrice != 10 || alert.Market != "Mercado A" {
		t.Errorf("alert price/market = %+v", alert)
	}
	if alert.Address != "RUA A, 10, Centro, Santiago/RS" || alert.DistanceKm != 1.2 {
		t.Errorf("alert location = %+v", alert)
	}
	if alert.Latitude != -29.1 || alert.Longitude != -54.8 {
		t.Errorf("alert coordinates = %f, %f", alert.Latitude, alert.Longitude)
	}
	if !report.Notified {
		t.Error("report should be notified")
	}

	call, ok := store.marked[1]
	if !ok || call.price == nil || *call.price != 8.5 || !call.belowTarget {
		t.Errorf("mark checked = %+v", call)
	}

	if len(filter.calls) != 1 || filter.calls[0].observations != "1 kg, sem dorsal" || filter.calls[0].offers != 2 {
		t.Errorf("filter calls = %+v", filter.calls)
	}
	if len(source.tokens) != 1 || source.tokens[0] != "token-1" {
		t.Errorf("tokens = %+v", source.tokens)
	}

	if len(notifier.sent) != 1 {
		t.Fatalf("notifications = %d, want 1", len(notifier.sent))
	}
	sent := notifier.sent[0]
	if sent.Level != notify.LevelWarning || len(sent.Fields) != 1 {
		t.Errorf("notification = %+v", sent)
	}
	wantName := "🍗 frango"
	wantValue := "**frango 1kg sem dorsal**\n" +
		"R$ 8,50 (alvo R$ 10,00)\n" +
		"📍 Mercado A • RUA A, 10, Centro, Santiago/RS • 1,2 km\n" +
		"🗺️ [-29.100000, -54.800000](https://www.google.com/maps?q=-29.100000,-54.800000)"
	if sent.Fields[0].Name != wantName || sent.Fields[0].Value != wantValue {
		t.Errorf("field = %+v\nwant name %q\nwant value %q", sent.Fields[0], wantName, wantValue)
	}
}

func TestCheckDoesNotRepeatAnAlertForTheSameDrop(t *testing.T) {
	store := &fakeStore{items: []store.WatchItem{
		{ID: 1, Item: "frango", Price: 10, LastAlertedAt: timePtr()},
	}}
	source := &fakeSource{offers: map[string][]Offer{
		"frango": {{Description: "frango 1kg", Price: 8}},
	}}
	notifier := &fakeNotifier{enabled: true}

	report, err := NewChecker(store, source, &fakeFilter{}, notifier).Check(context.Background(), "token")
	if err != nil {
		t.Fatalf("check: %v", err)
	}

	if len(report.Alerts) != 0 || report.Notified {
		t.Errorf("report = %+v, want no alert", report)
	}
	if call := store.marked[1]; !call.belowTarget {
		t.Error("the item is still below the target, the alert state must be kept")
	}
	if len(notifier.sent) != 0 {
		t.Errorf("notifications = %d, want 0", len(notifier.sent))
	}
}

func TestCheckClearsTheAlertStateWhenPriceIsBackAboveTarget(t *testing.T) {
	store := &fakeStore{items: []store.WatchItem{
		{ID: 1, Item: "frango", Price: 10, LastAlertedAt: timePtr()},
	}}
	source := &fakeSource{offers: map[string][]Offer{
		"frango": {{Description: "frango 1kg", Price: 12}},
	}}

	report, err := NewChecker(store, source, &fakeFilter{}, &fakeNotifier{enabled: true}).Check(context.Background(), "token")
	if err != nil {
		t.Fatalf("check: %v", err)
	}

	if len(report.Alerts) != 0 {
		t.Errorf("report = %+v, want no alert", report)
	}
	call := store.marked[1]
	if call.belowTarget {
		t.Error("the item is back above the target, the alert state must be cleared")
	}
	if call.price == nil || *call.price != 12 {
		t.Errorf("last price = %v, want 12", call.price)
	}
}

func TestCheckSkipsTheItemWhenTheFilterFails(t *testing.T) {
	store := &fakeStore{items: []store.WatchItem{{ID: 1, Item: "frango", Price: 10}}}
	source := &fakeSource{offers: map[string][]Offer{
		"frango": {{Description: "frango 1kg", Price: 8}},
	}}

	report, err := NewChecker(store, source, &fakeFilter{err: errors.New("model offline")}, &fakeNotifier{enabled: true}).
		Check(context.Background(), "token")
	if err != nil {
		t.Fatalf("check: %v", err)
	}

	if len(report.Alerts) != 0 || len(report.Failures) != 1 {
		t.Fatalf("report = %+v", report)
	}
	if report.Failures[0].Item != "frango" || !contains(report.Failures[0].Error, "model offline") {
		t.Errorf("failure = %+v", report.Failures[0])
	}
	if _, marked := store.marked[1]; marked {
		t.Error("a failed check must not update the item state")
	}
}

func TestCheckRecordsSourceFailures(t *testing.T) {
	store := &fakeStore{items: []store.WatchItem{{ID: 1, Item: "arroz", Price: 10}}}
	source := &fakeSource{errs: map[string]error{"arroz": errors.New("SEFAZ returned 401")}}

	report, err := NewChecker(store, source, &fakeFilter{}, &fakeNotifier{}).Check(context.Background(), "token")
	if err != nil {
		t.Fatalf("check: %v", err)
	}

	if len(report.Failures) != 1 || !contains(report.Failures[0].Error, "SEFAZ returned 401") {
		t.Errorf("failures = %+v", report.Failures)
	}
	if report.Notified {
		t.Error("a run without alerts must not notify")
	}
}

func TestCheckWithoutOffersClearsTheLastPrice(t *testing.T) {
	store := &fakeStore{items: []store.WatchItem{{ID: 1, Item: "arroz", Price: 10}}}
	source := &fakeSource{offers: map[string][]Offer{"arroz": {}}}

	report, err := NewChecker(store, source, &fakeFilter{}, &fakeNotifier{}).Check(context.Background(), "token")
	if err != nil {
		t.Fatalf("check: %v", err)
	}

	if len(report.Alerts) != 0 {
		t.Errorf("report = %+v", report)
	}
	call := store.marked[1]
	if call.price != nil || call.belowTarget {
		t.Errorf("mark checked = %+v, want no price and no alert", call)
	}
}

func TestCheckSendsOneSummaryForEveryAlert(t *testing.T) {
	items := make([]store.WatchItem, 30)
	offers := make(map[string][]Offer, 30)
	for index := range items {
		item := fmt.Sprintf("item-%02d", index)
		items[index] = store.WatchItem{ID: int64(index + 1), Item: item, Price: 10}
		offers[item] = []Offer{{Description: item, Price: 5}}
	}

	notifier := &fakeNotifier{enabled: true}
	report, err := NewChecker(&fakeStore{items: items}, &fakeSource{offers: offers}, &fakeFilter{}, notifier).
		Check(context.Background(), "token")
	if err != nil {
		t.Fatalf("check: %v", err)
	}

	if len(report.Alerts) != 30 {
		t.Fatalf("alerts = %d, want 30", len(report.Alerts))
	}
	if len(notifier.sent) != 1 {
		t.Fatalf("notifications = %d, want 1 summary", len(notifier.sent))
	}

	fields := notifier.sent[0].Fields
	if len(fields) != maxNotificationFields {
		t.Fatalf("fields = %d, want %d", len(fields), maxNotificationFields)
	}
	last := fields[len(fields)-1]
	if last.Name != "Outros" || last.Value != "6 itens não listados" {
		t.Errorf("last field = %+v", last)
	}
	if report.Alerts[0].Item != "item-00" {
		t.Errorf("alerts must follow the item order, got %+v", report.Alerts[0])
	}
}

func TestCheckKeepsTheSummaryWithinTheDiscordLimit(t *testing.T) {
	items := make([]store.WatchItem, 20)
	offers := make(map[string][]Offer, 20)
	longDescription := strings.Repeat("ARROZ ", 60)

	for index := range items {
		item := fmt.Sprintf("item-%02d", index)
		items[index] = store.WatchItem{ID: int64(index + 1), Item: item, Price: 10}
		offers[item] = []Offer{{
			Description: longDescription,
			Price:       5,
			Market:      "MERCADO",
			Address:     "RUA A, 10, CENTRO, Santiago/RS",
			DistanceKm:  1.2,
			Latitude:    -29.1,
			Longitude:   -54.8,
		}}
	}

	notifier := &fakeNotifier{enabled: true}
	report, err := NewChecker(&fakeStore{items: items}, &fakeSource{offers: offers}, &fakeFilter{}, notifier).
		Check(context.Background(), "token")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if len(report.Alerts) != 20 {
		t.Fatalf("alerts = %d, want 20", len(report.Alerts))
	}

	fields := notifier.sent[0].Fields
	if last := fields[len(fields)-1]; last.Name != "Outros" {
		t.Errorf("last field = %+v, want the Outros summary", last)
	}

	used := 0
	for _, field := range fields {
		used += len(field.Name) + len(field.Value) + 2
	}
	if used > maxNotificationChars+100 {
		t.Errorf("fields use %d bytes, over the %d budget", used, maxNotificationChars)
	}
}

func TestCheckReturnsTheStoreError(t *testing.T) {
	store := &fakeStore{err: errors.New("database down")}

	if _, err := NewChecker(store, &fakeSource{}, &fakeFilter{}, &fakeNotifier{}).Check(context.Background(), "token"); err == nil {
		t.Fatal("check should fail when the list fails")
	}
}

func contains(value, fragment string) bool {
	return strings.Contains(value, fragment)
}

func timePtr() *time.Time {
	now := time.Now()
	return &now
}
