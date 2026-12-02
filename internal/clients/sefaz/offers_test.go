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
     "estabelecimento": {"nomeFant": "1033 -PGL DISTRIBUICAO", "nomeContrib": "PGL LTDA",
       "nomeLograd": "AV PADRE ASSIS", "nroLograd": "60", "nomeBairro": "GASPAR DUTRA",
       "nomeMunic": "Santiago", "siglaUf": "RS", "kmDistancia": 2.78,
       "localizacao": {"latitude": -29.177915, "longitude": -54.85189}}},
    {"texDesc": "ARROZ PRATO FINO T1 1KG", "vlrItem": 5.99, "vlrDescItem": 0.2, "nomeUnidCom": "UN",
     "estabelecimento": {"nomeFant": null, "nomeContrib": "MERCADO CENTRAL",
       "nomeLograd": "RUA SETE", "nroLograd": "100", "nomeBairro": "CENTRO",
       "nomeMunic": "Santiago", "siglaUf": "RS", "kmDistancia": 0.68,
       "nroLatitude": -29.19, "nroLongitude": -54.87}}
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
	if first.Address != "AV PADRE ASSIS, 60, GASPAR DUTRA, Santiago/RS" || first.DistanceKm != 2.78 {
		t.Errorf("first location = %+v", first)
	}
	if first.Latitude != -29.177915 || first.Longitude != -54.85189 {
		t.Errorf("first coordinates = %f, %f", first.Latitude, first.Longitude)
	}
	if offers[1].Address != "RUA SETE, 100, CENTRO, Santiago/RS" || offers[1].DistanceKm != 0.68 {
		t.Errorf("second location = %+v", offers[1])
	}
	if offers[1].Latitude != -29.19 || offers[1].Longitude != -54.87 {
		t.Errorf("coordinates fallback = %f, %f", offers[1].Latitude, offers[1].Longitude)
	}
}

func TestMarketAddressSkipsMissingParts(t *testing.T) {
	tests := []struct {
		name string
		est  establishment
		want string
	}{
		{
			name: "street, number and city",
			est:  establishment{Street: "RUA A", Number: "10", City: "Santiago"},
			want: "RUA A, 10, Santiago",
		},
		{
			name: "district and city/state",
			est:  establishment{District: "CENTRO", City: "Santiago", State: "RS"},
			want: "CENTRO, Santiago/RS",
		},
		{
			name: "number without street",
			est:  establishment{Number: "10"},
			want: "10",
		},
		{
			name: "zero number and CEP as district",
			est:  establishment{Street: "AV X", Number: "0", District: "97700000", City: "Santiago", State: "RS"},
			want: "AV X, Santiago/RS",
		},
		{
			name: "empty",
			est:  establishment{},
			want: "",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := marketAddress(test.est); got != test.want {
				t.Errorf("marketAddress() = %q, want %q", got, test.want)
			}
		})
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

	source := NewPriceSource(NewClient(server.URL, 5*time.Second), DefaultParams, nil)
	_, err := source.SearchOffers(context.Background(), "token", "arroz")
	if err == nil {
		t.Fatal("search should fail")
	}
	if got := err.Error(); got != "SEFAZ returned 401: Authorization has been denied for this request." {
		t.Errorf("error = %q", got)
	}
}

func TestSearchOffersWarnsOnUnauthorized(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"message":"Authorization has been denied for this request."}`))
	}))
	defer server.Close()

	warner := &fakeWarner{}
	source := NewPriceSource(NewClient(server.URL, 5*time.Second), DefaultParams, warner)

	if _, err := source.SearchOffers(context.Background(), "expired", "arroz"); err == nil {
		t.Fatal("search should fail")
	}

	if len(warner.calls) != 1 {
		t.Fatalf("warnings = %d, want 1", len(warner.calls))
	}
	call := warner.calls[0]
	if call.endpoint != searchPath {
		t.Errorf("endpoint = %q, want %q", call.endpoint, searchPath)
	}
	if call.message != "Authorization has been denied for this request." {
		t.Errorf("message = %q", call.message)
	}
}

func TestSearchOffersDoesNotWarnOnOtherErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	warner := &fakeWarner{}
	source := NewPriceSource(NewClient(server.URL, 5*time.Second), DefaultParams, warner)

	if _, err := source.SearchOffers(context.Background(), "token", "arroz"); err == nil {
		t.Fatal("search should fail")
	}
	if len(warner.calls) != 0 {
		t.Errorf("warnings = %d, want 0", len(warner.calls))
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

	source := NewPriceSource(NewClient(server.URL, 5*time.Second), DefaultParams, nil)
	offers, err := source.SearchOffers(context.Background(), "token", "arroz")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(offers) != 2 || offers[0].Price != 3.79 {
		t.Fatalf("offers = %+v", offers)
	}
}

type warnerCall struct {
	endpoint string
	message  string
}

type fakeWarner struct {
	calls []warnerCall
}

func (f *fakeWarner) TokenRejected(endpoint, message string) {
	f.calls = append(f.calls, warnerCall{endpoint: endpoint, message: message})
}
