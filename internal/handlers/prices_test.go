package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/glenerpizzolato/back-prices/internal/clients/sefaz"
	"github.com/glenerpizzolato/back-prices/internal/config"
)

type recordedCall struct {
	token       string
	description string
	params      sefaz.SearchParams
}

type fakeSearcher struct {
	mu        sync.Mutex
	calls     []recordedCall
	responses map[string]*sefaz.SearchResponse
	errs      map[string]error
}

func (f *fakeSearcher) SearchByDescription(_ context.Context, token, description string, params sefaz.SearchParams) (*sefaz.SearchResponse, error) {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{token: token, description: description, params: params})
	f.mu.Unlock()

	if err, ok := f.errs[description]; ok {
		return nil, err
	}
	if response, ok := f.responses[description]; ok {
		return response, nil
	}
	return &sefaz.SearchResponse{StatusCode: http.StatusOK, Body: json.RawMessage(`[]`)}, nil
}

func doRequest(t *testing.T, handler http.HandlerFunc, authorization, body string) (int, APIResponse) {
	t.Helper()

	request := httptest.NewRequest(http.MethodPost, "/v1/prices", strings.NewReader(body))
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	var envelope APIResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode response: %v (body: %s)", err, recorder.Body.String())
	}
	return recorder.Code, envelope
}

func results(t *testing.T, envelope APIResponse) SearchPricesResponse {
	t.Helper()

	raw, err := json.Marshal(envelope.Data)
	if err != nil {
		t.Fatalf("encode data: %v", err)
	}

	var data SearchPricesResponse
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("decode data: %v", err)
	}
	return data
}

func TestSearchPricesReturnsOneResultPerItemInOrder(t *testing.T) {
	searcher := &fakeSearcher{responses: map[string]*sefaz.SearchResponse{
		"arroz":  {StatusCode: http.StatusOK, Body: json.RawMessage(`[{"produto":"arroz"}]`)},
		"frango": {StatusCode: http.StatusOK, Body: json.RawMessage(`[{"produto":"frango"}]`)},
	}}

	status, envelope := doRequest(t, SearchPrices(&config.Config{}, searcher), "Bearer token-123", `{"items":[" arroz ","frango","   "]} `)

	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d", status, http.StatusOK)
	}

	data := results(t, envelope)
	if len(data.Results) != 2 {
		t.Fatalf("results = %d, want 2", len(data.Results))
	}
	if data.Results[0].Term != "arroz" || data.Results[1].Term != "frango" {
		t.Fatalf("order changed: %+v", data.Results)
	}
	for _, result := range data.Results {
		if !result.Success {
			t.Errorf("%q should succeed", result.Term)
		}
	}
	if len(searcher.calls) != 2 {
		t.Errorf("calls = %d, want 2 (one per item)", len(searcher.calls))
	}
	for _, want := range []string{"arroz", "frango"} {
		if !slices.ContainsFunc(searcher.calls, func(call recordedCall) bool {
			return call.token == "token-123" && call.description == want
		}) {
			t.Errorf("calls = %+v, missing %q with the forwarded token", searcher.calls, want)
		}
	}
}

func TestSearchPricesUsesDefaultWindow(t *testing.T) {
	searcher := &fakeSearcher{}

	_, envelope := doRequest(t, SearchPrices(&config.Config{}, searcher), "token-123", `{"items":["arroz"]}`)

	data := results(t, envelope)
	if data.Search.Latitude == nil || *data.Search.Latitude != sefaz.DefaultParams.Latitude {
		t.Errorf("latitude = %v, want %v", data.Search.Latitude, sefaz.DefaultParams.Latitude)
	}
	if data.Search.Longitude == nil || *data.Search.Longitude != sefaz.DefaultParams.Longitude {
		t.Errorf("longitude = %v, want %v", data.Search.Longitude, sefaz.DefaultParams.Longitude)
	}
	if data.Search.RadiusKm == nil || *data.Search.RadiusKm != sefaz.DefaultParams.RadiusKm {
		t.Errorf("radius_km = %v, want %v", data.Search.RadiusKm, sefaz.DefaultParams.RadiusKm)
	}
	if data.Search.Days == nil || *data.Search.Days != sefaz.DefaultParams.Days {
		t.Errorf("days = %v, want %v", data.Search.Days, sefaz.DefaultParams.Days)
	}

	if len(searcher.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(searcher.calls))
	}
	params := searcher.calls[0].params
	if params.Latitude != sefaz.DefaultParams.Latitude || params.Longitude != sefaz.DefaultParams.Longitude ||
		params.RadiusKm != sefaz.DefaultParams.RadiusKm || params.Days != sefaz.DefaultParams.Days {
		t.Errorf("params = %+v, want the default window", params)
	}
}

func TestSearchPricesAcceptsDynamicWindow(t *testing.T) {
	searcher := &fakeSearcher{}

	body := `{"items":["arroz"],"search":{"latitude":-30.1234567,"longitude":-51.9876543,"radius_km":25,"days":7}}`
	status, envelope := doRequest(t, SearchPrices(&config.Config{}, searcher), "token-123", body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d", status, http.StatusOK)
	}

	if len(searcher.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(searcher.calls))
	}
	params := searcher.calls[0].params
	if params.Latitude != -30.123457 || params.Longitude != -51.987654 || params.RadiusKm != 25 || params.Days != 7 {
		t.Errorf("params = %+v", params)
	}

	data := results(t, envelope)
	if data.Search.Latitude == nil || *data.Search.Latitude != -30.123457 {
		t.Errorf("echoed latitude = %v", data.Search.Latitude)
	}
}

func TestSearchPricesRejectsInvalidWindow(t *testing.T) {
	tests := map[string]string{
		"latitude without longitude": `{"items":["arroz"],"search":{"latitude":-29.1}}`,
		"longitude without latitude": `{"items":["arroz"],"search":{"longitude":-54.8}}`,
		"latitude out of range":      `{"items":["arroz"],"search":{"latitude":91,"longitude":-54.8}}`,
		"longitude out of range":     `{"items":["arroz"],"search":{"latitude":-29.1,"longitude":181}}`,
		"radius too small":           `{"items":["arroz"],"search":{"radius_km":0}}`,
		"radius too large":           `{"items":["arroz"],"search":{"radius_km":101}}`,
		"days too small":             `{"items":["arroz"],"search":{"days":0}}`,
		"days too large":             `{"items":["arroz"],"search":{"days":31}}`,
	}

	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			searcher := &fakeSearcher{}
			status, _ := doRequest(t, SearchPrices(&config.Config{}, searcher), "token-123", body)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d", status, http.StatusBadRequest)
			}
			if len(searcher.calls) != 0 {
				t.Errorf("SEFAZ must not be called with an invalid window")
			}
		})
	}
}

func TestSearchPricesFallsBackToConfiguredToken(t *testing.T) {
	searcher := &fakeSearcher{}
	cfg := &config.Config{SefazToken: "env-token"}

	status, _ := doRequest(t, SearchPrices(cfg, searcher), "", `{"items":["arroz"]}`)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d", status, http.StatusOK)
	}
	if len(searcher.calls) != 1 || searcher.calls[0].token != "env-token" {
		t.Fatalf("calls = %+v", searcher.calls)
	}
}

func TestSearchPricesWithoutToken(t *testing.T) {
	searcher := &fakeSearcher{}

	status, _ := doRequest(t, SearchPrices(&config.Config{}, searcher), "", `{"items":["arroz"]}`)
	if status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", status, http.StatusUnauthorized)
	}
	if len(searcher.calls) != 0 {
		t.Errorf("SEFAZ must not be called without a token")
	}
}

func TestSearchPricesRejectsInvalidBody(t *testing.T) {
	searcher := &fakeSearcher{}
	handler := SearchPrices(&config.Config{}, searcher)

	for name, body := range map[string]string{
		"malformed":  `{"items":`,
		"empty list": `{"items":[]}`,
		"blank only": `{"items":["   ",""]}`,
	} {
		t.Run(name, func(t *testing.T) {
			status, _ := doRequest(t, handler, "token-123", body)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d", status, http.StatusBadRequest)
			}
		})
	}
}

func TestSearchPricesRejectsTooManyItems(t *testing.T) {
	searcher := &fakeSearcher{}

	items := make([]string, maxItems+1)
	for index := range items {
		items[index] = "item"
	}
	body, err := json.Marshal(SearchPricesRequest{Items: items})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}

	status, _ := doRequest(t, SearchPrices(&config.Config{}, searcher), "token-123", string(body))
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", status, http.StatusBadRequest)
	}
	if len(searcher.calls) != 0 {
		t.Errorf("SEFAZ must not be called when the list is rejected")
	}
}

func TestSearchPricesKeepsItemErrors(t *testing.T) {
	searcher := &fakeSearcher{
		responses: map[string]*sefaz.SearchResponse{
			"arroz": {StatusCode: http.StatusUnauthorized, Body: json.RawMessage(`{"message":"Authorization has been denied for this request."}`)},
		},
		errs: map[string]error{
			"frango": errors.New("connection refused"),
		},
	}

	status, envelope := doRequest(t, SearchPrices(&config.Config{}, searcher), "token-123", `{"items":["arroz","frango"]}`)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d", status, http.StatusOK)
	}

	data := results(t, envelope)
	if data.Results[0].Success || data.Results[0].SefazStatus != http.StatusUnauthorized {
		t.Errorf("arroz = %+v", data.Results[0])
	}
	if data.Results[0].Error != "Authorization has been denied for this request." {
		t.Errorf("arroz error = %q", data.Results[0].Error)
	}
	if data.Results[1].Success || !strings.Contains(data.Results[1].Error, "connection refused") {
		t.Errorf("frango = %+v", data.Results[1])
	}
}
