package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/glenerpizzolato/back-prices/internal/clients/sefaz"
	"github.com/glenerpizzolato/back-prices/internal/config"
)

const (
	maxBodyBytes = 64 << 10
	maxItems     = 20
	concurrency  = 5

	// Defaults for the search window: Santiago - RS, urban perimeter, receipts
	// from the last three days. They are used only when the request omits them.
	defaultLatitude  = -29.187964
	defaultLongitude = -54.878119
	defaultRadiusKm  = 10
	defaultDays      = 3

	maxRadiusKm = 100
	maxDays     = 30
)

// PriceSearcher is the slice of the SEFAZ client the handler needs.
type PriceSearcher interface {
	SearchByDescription(ctx context.Context, token, description string, params sefaz.SearchParams) (*sefaz.SearchResponse, error)
}

// SearchPricesRequest is one shopping list plus an optional search window. Each
// item becomes exactly one SEFAZ call.
type SearchPricesRequest struct {
	Items  []string     `json:"items"`
	Search SearchWindow `json:"search"`
}

// SearchWindow is the dynamic part of the query: every field is optional and
// falls back to the Santiago - RS defaults.
type SearchWindow struct {
	Latitude  *float64 `json:"latitude,omitempty"`
	Longitude *float64 `json:"longitude,omitempty"`
	RadiusKm  *int     `json:"radius_km,omitempty"`
	Days      *int     `json:"days,omitempty"`
}

// PriceResult is the answer for one item. Data keeps the SEFAZ payload raw
// because its shape is not documented yet.
type PriceResult struct {
	Term        string          `json:"term"`
	Success     bool            `json:"success"`
	SefazStatus int             `json:"sefaz_status"`
	Data        json.RawMessage `json:"data,omitempty"`
	Error       string          `json:"error,omitempty"`
}

// SearchPricesResponse holds one result per requested item, in the same order,
// plus the window that was actually used.
type SearchPricesResponse struct {
	Search  SearchWindow  `json:"search"`
	Results []PriceResult `json:"results"`
}

// SearchPrices returns a handler that queries the Menor Preço API once per
// item, in parallel up to the code-level concurrency, and returns every result.
// It is a pass-through: no normalization, no price comparison, no cache.
func SearchPrices(cfg *config.Config, searcher PriceSearcher) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := sefaz.NormalizeToken(r.Header.Get("Authorization"))
		if token == "" {
			token = sefaz.NormalizeToken(cfg.SefazToken)
		}
		if token == "" {
			JSONError(w, http.StatusUnauthorized, "missing Gov.br token: send it in the Authorization header (Bearer <jwt>)")
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

		var payload SearchPricesRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			JSONError(w, http.StatusBadRequest, `invalid body: send {"items": ["item 1"], "search": {"latitude": -29.1879, "longitude": -54.8781, "radius_km": 10, "days": 3}}`)
			return
		}

		items := normalizeItems(payload.Items)
		if len(items) == 0 {
			JSONError(w, http.StatusBadRequest, "at least one item is required in \"items\"")
			return
		}
		if len(items) > maxItems {
			JSONError(w, http.StatusBadRequest, "at most "+strconv.Itoa(maxItems)+" items per request")
			return
		}

		window, params, err := resolveSearchWindow(payload.Search)
		if err != nil {
			JSONError(w, http.StatusBadRequest, err.Error())
			return
		}

		results := make([]PriceResult, len(items))
		sem := make(chan struct{}, concurrency)
		var wg sync.WaitGroup

		for index, item := range items {
			wg.Add(1)
			go func(index int, item string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				results[index] = searchItem(r.Context(), token, item, params, searcher)
			}(index, item)
		}
		wg.Wait()

		JSONResponse(w, http.StatusOK, "search completed", SearchPricesResponse{Search: window, Results: results})
	}
}

// resolveSearchWindow fills the omitted fields with the defaults, validates the
// values and returns both the effective window (echoed back) and the SEFAZ
// parameters.
func resolveSearchWindow(window SearchWindow) (SearchWindow, sefaz.SearchParams, error) {
	if (window.Latitude == nil) != (window.Longitude == nil) {
		return window, sefaz.SearchParams{}, errors.New("latitude and longitude must be sent together")
	}

	latitude, longitude := defaultLatitude, defaultLongitude
	if window.Latitude != nil {
		latitude, longitude = *window.Latitude, *window.Longitude
	}
	if latitude < -90 || latitude > 90 {
		return window, sefaz.SearchParams{}, errors.New("latitude must be between -90 and 90")
	}
	if longitude < -180 || longitude > 180 {
		return window, sefaz.SearchParams{}, errors.New("longitude must be between -180 and 180")
	}

	radiusKm := defaultRadiusKm
	if window.RadiusKm != nil {
		radiusKm = *window.RadiusKm
	}
	if radiusKm < 1 || radiusKm > maxRadiusKm {
		return window, sefaz.SearchParams{}, fmt.Errorf("radius_km must be between 1 and %d", maxRadiusKm)
	}

	days := defaultDays
	if window.Days != nil {
		days = *window.Days
	}
	if days < 1 || days > maxDays {
		return window, sefaz.SearchParams{}, fmt.Errorf("days must be between 1 and %d", maxDays)
	}

	latitude, longitude = roundCoordinate(latitude), roundCoordinate(longitude)
	effective := SearchWindow{Latitude: &latitude, Longitude: &longitude, RadiusKm: &radiusKm, Days: &days}

	return effective, sefaz.SearchParams{
		Latitude:  latitude,
		Longitude: longitude,
		RadiusKm:  radiusKm,
		Days:      days,
	}, nil
}

func searchItem(ctx context.Context, token, item string, params sefaz.SearchParams, searcher PriceSearcher) PriceResult {
	result := PriceResult{Term: item}

	response, err := searcher.SearchByDescription(ctx, token, item, params)
	if err != nil {
		slog.Default().Warn("SEFAZ search failed", "term", item, "error", err)
		result.Error = "failed to call SEFAZ: " + err.Error()
		return result
	}

	result.SefazStatus = response.StatusCode
	if response.StatusCode != http.StatusOK {
		result.Error = response.ErrorMessage()
		return result
	}

	result.Success = true
	result.Data = response.Body
	return result
}

// normalizeItems trims every term and drops the empty ones, keeping the
// original order (and duplicates, since each item is one API call).
func normalizeItems(items []string) []string {
	normalized := make([]string, 0, len(items))
	for _, item := range items {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			normalized = append(normalized, trimmed)
		}
	}
	return normalized
}

// roundCoordinate keeps the 6 decimals the SEFAZ app uses, avoiding float noise
// in the echoed window.
func roundCoordinate(value float64) float64 {
	return math.Round(value*1e6) / 1e6
}
