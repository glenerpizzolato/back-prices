package deepseek

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/glenerpizzolato/back-prices/internal/alerts"
)

func testOffers() []alerts.Offer {
	return []alerts.Offer{
		{Description: "frango 700g com dorsal", Price: 6.9, Market: "Mercado A"},
		{Description: "frango 1kg sem dorsal", Price: 18.5, Market: "Mercado B"},
		{Description: "coxa de frango 1kg", Price: 12, Market: "Mercado C"},
	}
}

func TestFilterWithoutAPIKeyKeepsEveryOffer(t *testing.T) {
	client := NewClient("", "http://127.0.0.1:1", "deepseek-chat", time.Second)

	offers, err := client.Filter(context.Background(), "frango", "1 kg, sem dorsal", testOffers())
	if err != nil {
		t.Fatalf("filter: %v", err)
	}
	if len(offers) != 3 {
		t.Errorf("offers = %d, want 3 (no key means pass-through)", len(offers))
	}
}

func TestFilterWithoutObservationsKeepsEveryOffer(t *testing.T) {
	client := NewClient("key", "http://127.0.0.1:1", "deepseek-chat", time.Second)

	offers, err := client.Filter(context.Background(), "frango", "   ", testOffers())
	if err != nil {
		t.Fatalf("filter: %v", err)
	}
	if len(offers) != 3 {
		t.Errorf("offers = %d, want 3 (nothing to interpret)", len(offers))
	}
}

func TestFilterKeepsOnlyTheAcceptedOffers(t *testing.T) {
	var received chatRequest

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer key" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatalf("decode request: %v", err)
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": `{"keep":[1]}`}}},
		})
	}))
	defer server.Close()

	client := NewClient("key", server.URL, "deepseek-chat", time.Second)
	offers, err := client.Filter(context.Background(), "frango", "1 kg, sem dorsal", testOffers())
	if err != nil {
		t.Fatalf("filter: %v", err)
	}

	if len(offers) != 1 || offers[0].Description != "frango 1kg sem dorsal" {
		t.Fatalf("offers = %+v", offers)
	}

	if received.Model != "deepseek-chat" {
		t.Errorf("model = %q", received.Model)
	}
	if received.Temperature != 0 || received.Stream {
		t.Errorf("request = %+v", received)
	}
	if received.ResponseFormat["type"] != "json_object" {
		t.Errorf("response format = %+v", received.ResponseFormat)
	}
	if len(received.Messages) != 2 {
		t.Fatalf("messages = %+v", received.Messages)
	}

	prompt := received.Messages[1].Content
	for _, want := range []string{"frango", "1 kg, sem dorsal", "0. frango 700g com dorsal", "2. coxa de frango 1kg"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt misses %q:\n%s", want, prompt)
		}
	}
}

func TestFilterDropsInvalidIndexes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": `{"keep":[2,2,9,-1]}`}}},
		})
	}))
	defer server.Close()

	offers, err := NewClient("key", server.URL, "deepseek-chat", time.Second).
		Filter(context.Background(), "frango", "1 kg", testOffers())
	if err != nil {
		t.Fatalf("filter: %v", err)
	}

	if len(offers) != 1 || offers[0].Description != "coxa de frango 1kg" {
		t.Fatalf("offers = %+v", offers)
	}
}

func TestFilterAcceptsAnEmptyKeep(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": `{"keep":[]}`}}},
		})
	}))
	defer server.Close()

	offers, err := NewClient("key", server.URL, "deepseek-chat", time.Second).
		Filter(context.Background(), "frango", "1 kg", testOffers())
	if err != nil {
		t.Fatalf("filter: %v", err)
	}
	if len(offers) != 0 {
		t.Errorf("offers = %+v, want none", offers)
	}
}

func TestFilterReturnsTheAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"invalid api key"}`))
	}))
	defer server.Close()

	_, err := NewClient("secret-key", server.URL, "deepseek-chat", time.Second).
		Filter(context.Background(), "frango", "1 kg", testOffers())
	if err == nil {
		t.Fatal("filter should fail")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Errorf("error = %v", err)
	}
	if strings.Contains(err.Error(), "secret-key") {
		t.Error("the API key must never appear in the error")
	}
}

func TestFilterRejectsAnInvalidAnswer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": "não sei"}}},
		})
	}))
	defer server.Close()

	_, err := NewClient("key", server.URL, "deepseek-chat", time.Second).
		Filter(context.Background(), "frango", "1 kg", testOffers())
	if err == nil {
		t.Fatal("filter should fail on a non-JSON answer")
	}
}

func TestFilterWithoutChoicesFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{}})
	}))
	defer server.Close()

	_, err := NewClient("key", server.URL, "deepseek-chat", time.Second).
		Filter(context.Background(), "frango", "1 kg", testOffers())
	if err == nil || !strings.Contains(err.Error(), "no choices") {
		t.Fatalf("error = %v", err)
	}
}
