// Package sefaz is the HTTP client for the Menor Preço API (SEFAZ-RS), the
// public price source of the Nota Fiscal Gaúcha program.
package sefaz

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const searchPath = "/API/ConsultaMenorPreco/api/v1/Item/PorDescricao"

// DefaultTimeout is the timeout of one SEFAZ call. It is a code constant, not
// an environment variable: the API is fast (~0.3 s per term) and a deploy-time
// knob would only make the check behave differently between environments.
const DefaultTimeout = 20 * time.Second

// origin is the Origin sent by the official Capacitor app. The API answers
// without it, but keeping the same header avoids surprises if the server ever
// starts checking the origin after authentication.
const origin = "capacitor://localhost"

// Client talks to the Menor Preço API. It is stateless: the bearer token is
// always the caller's, passed on every request and never stored.
type Client struct {
	baseURL string
	http    *http.Client
}

// SearchParams carries the geolocation window of the search.
type SearchParams struct {
	Latitude  float64
	Longitude float64
	RadiusKm  int
	Days      int
}

// SearchResponse is the raw answer of the API for a single item. The payload
// shape is not documented yet, so Body is kept as raw JSON.
type SearchResponse struct {
	StatusCode int
	Body       json.RawMessage
}

func NewClient(baseURL string, timeout time.Duration) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    &http.Client{Timeout: timeout},
	}
}

// SearchByDescription runs a single search for one item description. Transport
// failures come back as error; HTTP error statuses come back in the response so
// the caller can forward them to the frontend.
func (c *Client) SearchByDescription(ctx context.Context, token, description string, params SearchParams) (*SearchResponse, error) {
	endpoint, err := url.Parse(c.baseURL + searchPath)
	if err != nil {
		return nil, fmt.Errorf("invalid SEFAZ URL: %w", err)
	}

	query := endpoint.Query()
	query.Set("pesquisa.descricao", description)
	query.Set("pesquisa.latitude", strconv.FormatFloat(params.Latitude, 'f', -1, 64))
	query.Set("pesquisa.longitude", strconv.FormatFloat(params.Longitude, 'f', -1, 64))
	query.Set("pesquisa.nroKmDistancia", strconv.Itoa(params.RadiusKm))
	query.Set("pesquisa.nroDiaPrz", strconv.Itoa(params.Days))
	query.Set("pesquisa.ordenarPor", "0")
	query.Set("pesquisa.ordem", "0")
	endpoint.RawQuery = query.Encode()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("build SEFAZ request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	request.Header.Set("Accept", "application/json, text/plain, */*")
	request.Header.Set("Origin", origin)

	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("call SEFAZ: %w", err)
	}
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("read SEFAZ response: %w", err)
	}

	return &SearchResponse{StatusCode: response.StatusCode, Body: json.RawMessage(body)}, nil
}

// ErrorMessage extracts the API error message, falling back to a short excerpt
// of the body when the payload is not the expected {"message": "..."} object.
func (r *SearchResponse) ErrorMessage() string {
	var payload struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(r.Body, &payload); err == nil && payload.Message != "" {
		return payload.Message
	}

	excerpt := strings.TrimSpace(string(r.Body))
	if len(excerpt) > 200 {
		excerpt = excerpt[:200] + "..."
	}
	if excerpt == "" {
		excerpt = http.StatusText(r.StatusCode)
	}
	return excerpt
}

// NormalizeToken accepts both the bare JWT and a full "Bearer <jwt>" value, so
// a token copied from the browser or from a curl command works as is.
func NormalizeToken(token string) string {
	token = strings.TrimSpace(token)
	if len(token) >= 7 && strings.EqualFold(token[:7], "bearer ") {
		return strings.TrimSpace(token[7:])
	}
	return token
}
