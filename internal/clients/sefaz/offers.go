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
	Description   string  `json:"texDesc"`
	Value         float64 `json:"vlrItem"`
	Discount      float64 `json:"vlrDescItem"`
	Unit          string  `json:"nomeUnidCom"`
	Establishment struct {
		FantasyName string  `json:"nomeFant"`
		Name        string  `json:"nomeContrib"`
		DistanceKm  float64 `json:"kmDistancia"`
	} `json:"estabelecimento"`
}

// PriceSource searches the Menor Preço API for one item and returns its offers.
type PriceSource struct {
	client *Client
	params SearchParams
}

func NewPriceSource(client *Client, params SearchParams) *PriceSource {
	return &PriceSource{client: client, params: params}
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

		offers = append(offers, alerts.Offer{
			Description: description,
			Price:       item.Value,
			Market:      marketName(item),
			Unit:        strings.TrimSpace(item.Unit),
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
