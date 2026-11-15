package sefaz

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSearchByDescriptionSendsExpectedRequest(t *testing.T) {
	var (
		gotPath   string
		gotQuery  map[string]string
		gotAuth   string
		gotAccept string
		gotOrigin string
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		gotOrigin = r.Header.Get("Origin")

		query := r.URL.Query()
		gotQuery = map[string]string{}
		for _, key := range []string{
			"pesquisa.descricao",
			"pesquisa.latitude",
			"pesquisa.longitude",
			"pesquisa.nroKmDistancia",
			"pesquisa.nroDiaPrz",
			"pesquisa.ordenarPor",
			"pesquisa.ordem",
		} {
			gotQuery[key] = query.Get(key)
		}

		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"produto":"arroz","valor":32.9}]`))
	}))
	defer server.Close()

	client := NewClient(server.URL, 5*time.Second)
	response, err := client.SearchByDescription(context.Background(), "abc123", "arroz branco", SearchParams{
		Latitude:  -29.187964,
		Longitude: -54.878119,
		RadiusKm:  10,
		Days:      3,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.StatusCode, http.StatusOK)
	}
	if gotPath != searchPath {
		t.Errorf("path = %q, want %q", gotPath, searchPath)
	}
	if gotAuth != "Bearer abc123" {
		t.Errorf("Authorization = %q, want %q", gotAuth, "Bearer abc123")
	}
	if gotAccept != "application/json, text/plain, */*" {
		t.Errorf("Accept = %q", gotAccept)
	}
	if gotOrigin != origin {
		t.Errorf("Origin = %q, want %q", gotOrigin, origin)
	}

	wantQuery := map[string]string{
		"pesquisa.descricao":      "arroz branco",
		"pesquisa.latitude":       "-29.187964",
		"pesquisa.longitude":      "-54.878119",
		"pesquisa.nroKmDistancia": "10",
		"pesquisa.nroDiaPrz":      "3",
		"pesquisa.ordenarPor":     "0",
		"pesquisa.ordem":          "0",
	}
	for key, want := range wantQuery {
		if got := gotQuery[key]; got != want {
			t.Errorf("query %s = %q, want %q", key, got, want)
		}
	}

	if string(response.Body) != `[{"produto":"arroz","valor":32.9}]` {
		t.Errorf("body = %s", response.Body)
	}
}

func TestSearchByDescriptionKeepsErrorStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"message":"Authorization has been denied for this request."}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, 5*time.Second)
	response, err := client.SearchByDescription(context.Background(), "expired", "arroz", SearchParams{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", response.StatusCode, http.StatusUnauthorized)
	}
	if got, want := response.ErrorMessage(), "Authorization has been denied for this request."; got != want {
		t.Errorf("ErrorMessage() = %q, want %q", got, want)
	}
}

func TestErrorMessageFallsBackToBody(t *testing.T) {
	response := &SearchResponse{StatusCode: http.StatusBadGateway, Body: []byte(`<html>erro</html>`)}
	if got, want := response.ErrorMessage(), "<html>erro</html>"; got != want {
		t.Errorf("ErrorMessage() = %q, want %q", got, want)
	}

	empty := &SearchResponse{StatusCode: http.StatusBadGateway}
	if got, want := empty.ErrorMessage(), "Bad Gateway"; got != want {
		t.Errorf("ErrorMessage() = %q, want %q", got, want)
	}
}

func TestNormalizeToken(t *testing.T) {
	tests := map[string]string{
		"abc123":            "abc123",
		"  abc123  ":        "abc123",
		"Bearer abc123":     "abc123",
		"bearer   abc123  ": "abc123",
		"":                  "",
	}

	for input, want := range tests {
		if got := NormalizeToken(input); got != want {
			t.Errorf("NormalizeToken(%q) = %q, want %q", input, got, want)
		}
	}
}
