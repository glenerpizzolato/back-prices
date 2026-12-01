package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCodeChallengeRFC7636(t *testing.T) {
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	const want = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	if got := codeChallenge(verifier); got != want {
		t.Fatalf("codeChallenge() = %q, want %q", got, want)
	}
}

func TestBuildAuthorizeURL(t *testing.T) {
	raw := buildAuthorizeURL("state1", "nonce1", "challenge1", redirectURI, defaultScope)
	if !strings.HasPrefix(raw, authorizeURL+"?") {
		t.Fatalf("unexpected prefix: %s", raw)
	}

	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("invalid URL: %v", err)
	}
	q := u.Query()
	want := map[string]string{
		"response_type":         "code",
		"client_id":             clientID,
		"redirect_uri":          redirectURI,
		"state":                 "state1",
		"nonce":                 "nonce1",
		"code_challenge":        "challenge1",
		"code_challenge_method": "S256",
	}
	for k, v := range want {
		if got := q.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if got := q.Get("scope"); got != defaultScope {
		t.Errorf("scope = %q, want %q", got, defaultScope)
	}
}

func TestPostFormWrappedSEFAZError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
  {
    "id": "",
    "message": "Ocorreu um erro ao processar a ação. Por favor, tente novamente mais tarde. Se problema persistir consulte um administrador.",
    "field": "",
    "detail": "Erro registrado no log em 16/11/2026 07:51."
  }
]`))
	}))
	defer srv.Close()

	_, err := postForm(srv.URL, url.Values{"ambiente": {"Homologacao"}})
	if err == nil {
		t.Fatal("expected an error")
	}
	msg := err.Error()
	for _, want := range []string{"HTTP 500", "Ocorreu um erro ao processar", "Erro registrado no log", "ambiente"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q does not contain %q", msg, want)
		}
	}
}
