package sefaz

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// payloadFixture mirrors the real PorDescricao answer: "itens" repeats one
// entry per receipt, "itensComAgrupamento" has one entry per product and
// establishment.
const payloadFixture = `{
  "itens": [
    {"texDesc": "ARROZ SAO PEDRO T1 1KG", "vlrItem": 3.79, "nomeUnidCom": "UN",
     "estabelecimento": {"nomeFant": "1033 -PGL", "nomeContrib": "PGL LTDA", "kmDistancia": 2.78}},
    {"texDesc": "ARROZ SAO PEDRO T1 1KG", "vlrItem": 3.99, "nomeUnidCom": "UN",
     "estabelecimento": {"nomeFant": "1033 -PGL", "nomeContrib": "PGL LTDA", "kmDistancia": 2.78}}
  ],
  "itensComAgrupamento": [
    {"texDesc": "ARROZ SAO PEDRO T1 1KG", "vlrItem": 3.79, "vlrDescItem": 0, "nomeUnidCom": "UN",
     "estabelecimento": {"nomeFant": "1033 -PGL DISTRIBUICAO", "nomeContrib": "PGL LTDA", "kmDistancia": 2.78}},
    {"texDesc": "ARROZ PRATO FINO T1 1KG", "vlrItem": 5.99, "vlrDescItem": 0.2, "nomeUnidCom": "UN",
     "estabelecimento": {"nomeFant": null, "nomeContrib": "MERCADO CENTRAL", "kmDistancia": 0.68}}
  ],
  "menorPreco": 3.79,
  "qtdItens": 2
}`

func TestParseOffersPrefersTheGroupedList(t *testing.T) {
	offers, err := parseOffers(json.RawMessage(payloadFixture))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	if len(offers) != 2 {
		t.Fatalf("offers = %d, want 2", len(offers))
	}
	first := offers[0]
	if first.Description != "ARROZ SAO PEDRO T1 1KG" || first.Price != 3.79 || first.Market != "1033 -PGL DISTRIBUICAO" || first.Unit != "UN" {
		t.Errorf("first offer = %+v", first)
	}
	if offers[1].Market != "MERCADO CENTRAL" {
		t.Errorf("market fallback = %q, want the contribuinte name", offers[1].Market)
	}
}

func TestParseOffersFallsBackToTheRawList(t *testing.T) {
	body := `{"itens": [
		{"texDesc": "LEITE INTEGRAL 1L", "vlrItem": 4.49, "nomeUnidCom": "UN",
		 "estabelecimento": {"nomeFant": "MERCADO A", "nomeContrib": "A LTDA"}}
	]}`

	offers, err := parseOffers(json.RawMessage(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(offers) != 1 || offers[0].Price != 4.49 || offers[0].Market != "MERCADO A" {
		t.Fatalf("offers = %+v", offers)
	}
}

func TestParseOffersSkipsUnusableEntries(t *testing.T) {
	body := `{"itensComAgrupamento": [
		{"texDesc": "", "vlrItem": 3.79},
		{"texDesc": "ARROZ", "vlrItem": 0},
		{"texDesc": "ARROZ", "vlrItem": -1},
		{"texDesc": "  ARROZ BOM 1KG  ", "vlrItem": 4.5}
	]}`

	offers, err := parseOffers(json.RawMessage(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(offers) != 1 || offers[0].Description != "ARROZ BOM 1KG" {
		t.Fatalf("offers = %+v", offers)
	}
}

func TestParseOffersCapsTheList(t *testing.T) {
	items := make([]string, maxOffers+10)
	for index := range items {
		items[index] = fmt.Sprintf(`{"texDesc":"ITEM %d","vlrItem":%d}`, index, index+1)
	}

	body := `{"itensComAgrupamento": [` + strings.Join(items, ",") + `]}`
	offers, err := parseOffers(json.RawMessage(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(offers) != maxOffers {
		t.Fatalf("offers = %d, want %d", len(offers), maxOffers)
	}
}

func TestParseOffersRejectsAnUnexpectedBody(t *testing.T) {
	if _, err := parseOffers(json.RawMessage(`<html>`)); err == nil {
		t.Fatal("an HTML body should fail to decode")
	}
}

func TestSearchOffersReturnsTheAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"message":"Authorization has been denied for this request."}`))
	}))
	defer server.Close()

	source := NewPriceSource(NewClient(server.URL, 5*time.Second), DefaultParams)
	_, err := source.SearchOffers(context.Background(), "token", "arroz")
	if err == nil {
		t.Fatal("search should fail")
	}
	if got := err.Error(); got != "SEFAZ returned 401: Authorization has been denied for this request." {
		t.Errorf("error = %q", got)
	}
}

func TestSearchOffersParsesTheResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("pesquisa.descricao"); got != "arroz" {
			t.Errorf("descricao = %q", got)
		}
		w.Write([]byte(payloadFixture))
	}))
	defer server.Close()

	source := NewPriceSource(NewClient(server.URL, 5*time.Second), DefaultParams)
	offers, err := source.SearchOffers(context.Background(), "token", "arroz")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(offers) != 2 || offers[0].Price != 3.79 {
		t.Fatalf("offers = %+v", offers)
	}
}
