package sefaz

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/glenerpizzolato/back-prices/internal/alerts"
)

// DefaultParams is the search window used by the watch list checks and as the
// fallback of POST /v1/prices: Santiago - RS, urban perimeter, receipts from
// the last three days.
var DefaultParams = SearchParams{
	Latitude:  -29.187964,
	Longitude: -54.878119,
	RadiusKm:  10,
	Days:      3,
}

// maxOffers caps how many offers one item can produce. The API answers with
// the 100 cheapest receipts already grouped, so the cap is only a safety net
// for the LLM prompt size.
const maxOffers = 120

// pricePayload is the documented part of the PorDescricao answer. The API
// returns the same list twice: "itens" (one entry per receipt) and
// "itensComAgrupamento" (one entry per product and establishment, with
// qtdAgrupados counting the receipts). The grouped list is smaller and loses
// nothing, so it is preferred.
type pricePayload struct {
	Itens            []priceItem `json:"itens"`
	ItensAgrupamento []priceItem `json:"itensComAgrupamento"`
}

type priceItem struct {
	Description   string        `json:"texDesc"`
	Value         float64       `json:"vlrItem"`
	Discount      float64       `json:"vlrDescItem"`
	Unit          string        `json:"nomeUnidCom"`
	Establishment establishment `json:"estabelecimento"`
}

// establishment is the store that issued the receipt. The API repeats the
// coordinates in two places: the "localizacao" object and the flat
// nroLatitude/nroLongitude fields.
type establishment struct {
	FantasyName string  `json:"nomeFant"`
	Name        string  `json:"nomeContrib"`
	Street      string  `json:"nomeLograd"`
	Number      string  `json:"nroLograd"`
	District    string  `json:"nomeBairro"`
	City        string  `json:"nomeMunic"`
	State       string  `json:"siglaUf"`
	DistanceKm  float64 `json:"kmDistancia"`
	Latitude    float64 `json:"nroLatitude"`
	Longitude   float64 `json:"nroLongitude"`
	Location    struct {
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
	} `json:"localizacao"`
}

// TokenWarner is notified when the API rejects the service token, so the
// operator can refresh SEFAZ_TOKEN before the whole watch list fails.
type TokenWarner interface {
	TokenRejected(endpoint, message string)
}

// PriceSource searches the Menor Preço API for one item and returns its offers.
type PriceSource struct {
	client *Client
	params SearchParams
	warner TokenWarner
}

func NewPriceSource(client *Client, params SearchParams, warner TokenWarner) *PriceSource {
	return &PriceSource{client: client, params: params, warner: warner}
}

// SearchOffers calls PorDescricao for one item and turns the payload into
// offers. The price is the item value (vlrItem), the same number the official
// app shows as the product price; the discount (vlrDescItem) is informational
// and does not change the comparison.
func (p *PriceSource) SearchOffers(ctx context.Context, token, item string) ([]alerts.Offer, error) {
	response, err := p.client.SearchByDescription(ctx, token, item, p.params)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		if response.StatusCode == http.StatusUnauthorized && p.warner != nil {
			p.warner.TokenRejected(searchPath, response.ErrorMessage())
		}
		return nil, fmt.Errorf("SEFAZ returned %d: %s", response.StatusCode, response.ErrorMessage())
	}

	return parseOffers(response.Body)
}

// parseOffers reads the payload and keeps only the offers that carry a usable
// description and price.
func parseOffers(body json.RawMessage) ([]alerts.Offer, error) {
	var payload pricePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode SEFAZ payload: %w", err)
	}

	items := payload.ItensAgrupamento
	if len(items) == 0 {
		items = payload.Itens
	}

	offers := make([]alerts.Offer, 0, len(items))
	for _, item := range items {
		description := strings.TrimSpace(item.Description)
		if description == "" || item.Value <= 0 {
			continue
		}

		latitude, longitude := coordinates(item.Establishment)
		offers = append(offers, alerts.Offer{
			Description: description,
			Price:       item.Value,
			Market:      marketName(item),
			Unit:        strings.TrimSpace(item.Unit),
			Address:     marketAddress(item.Establishment),
			DistanceKm:  item.Establishment.DistanceKm,
			Latitude:    latitude,
			Longitude:   longitude,
		})
		if len(offers) == maxOffers {
			break
		}
	}

	return offers, nil
}

func marketName(item priceItem) string {
	if name := strings.TrimSpace(item.Establishment.FantasyName); name != "" {
		return name
	}
	return strings.TrimSpace(item.Establishment.Name)
}

// marketAddress joins the street, number, district and city/state into one
// line, skipping whatever the API leaves empty.
func marketAddress(est establishment) string {
	street := strings.TrimSpace(est.Street)
	if number := strings.TrimSpace(est.Number); number != "" && number != "0" {
		if street == "" {
			street = number
		} else {
			street += ", " + number
		}
	}

	parts := make([]string, 0, 3)
	if street != "" {
		parts = append(parts, street)
	}
	// Some establishments come without a neighborhood and the API puts the
	// CEP in nomeBairro; showing eight digits as a district only adds noise.
	if district := strings.TrimSpace(est.District); district != "" && !isDigits(district) {
		parts = append(parts, district)
	}
	if city := strings.TrimSpace(est.City); city != "" {
		if state := strings.TrimSpace(est.State); state != "" {
			city += "/" + state
		}
		parts = append(parts, city)
	}
	return strings.Join(parts, ", ")
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func coordinates(est establishment) (float64, float64) {
	if est.Location.Latitude != 0 || est.Location.Longitude != 0 {
		return est.Location.Latitude, est.Location.Longitude
	}
	return est.Latitude, est.Longitude
}
