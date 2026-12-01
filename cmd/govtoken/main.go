// Command govtoken obtains an access token for the Menor Preço API by walking
// the official Gov.br login in the desktop browser. It reuses the public OAuth
// client of the Menor Preço Brasil app (PKCE, no client secret on our side) and
// the same token endpoint the app calls, so no phone and no proxy are needed.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const (
	clientID      = "p-mprs.sefaz.rs.gov.br"
	authorizeURL  = "https://sso.acesso.gov.br/authorize"
	tokenURL      = "https://mprs.sefaz.rs.gov.br/API/ConsultaMenorPrecoBrasil/api/v1/Login/token"
	refreshURL    = "https://mprs.sefaz.rs.gov.br/API/ConsultaMenorPrecoBrasil/api/v1/Login/refresh_token"
	redirectPath  = "/spikes/redirect"
	redirectURI   = "http://localhost:8100" + redirectPath
	defaultScope  = "openid email profile govbr_confiabilidades"
	ambiente      = "Producao"
	codeVerifierN = 90
)

type tokenResponse struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	ExpiresIn        int    `json:"expires_in"`
	TokenType        string `json:"token_type"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func main() {
	var (
		out     = flag.String("out", "", "write the access token to this file instead of only printing it")
		refresh = flag.String("refresh", "", "exchange a refresh token for a new access token and exit")
		noOpen  = flag.Bool("no-open", false, "print the login URL but do not open the browser")
		timeout = flag.Duration("timeout", 5*time.Minute, "how long to wait for the browser login")
	)
	flag.Parse()

	if *refresh != "" {
		tok, err := refreshToken(*refresh)
		if err != nil {
			log.Fatalf("refresh failed: %v", err)
		}
		printToken(tok, "")
		return
	}

	verifier, err := randomString(codeVerifierN)
	if err != nil {
		log.Fatalf("generating code verifier: %v", err)
	}
	state, err := randomString(32)
	if err != nil {
		log.Fatalf("generating state: %v", err)
	}
	nonce, err := randomString(16)
	if err != nil {
		log.Fatalf("generating nonce: %v", err)
	}

	loginURL := buildAuthorizeURL(state, nonce, codeChallenge(verifier), redirectURI, defaultScope)

	codeCh := make(chan string, 1)
	errCh := make(chan error, 1)

	mux := http.NewServeMux()
	mux.HandleFunc(redirectPath, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if e := q.Get("error"); e != "" {
			desc := q.Get("error_description")
			errCh <- fmt.Errorf("gov.br returned %q: %s", e, desc)
			http.Error(w, "Login failed: "+e, http.StatusBadRequest)
			return
		}
		if q.Get("state") != state {
			errCh <- errors.New("state mismatch on callback (possible CSRF)")
			http.Error(w, "Invalid state", http.StatusBadRequest)
			return
		}
		code := q.Get("code")
		if code == "" {
			errCh <- errors.New("callback without code")
			http.Error(w, "Missing code", http.StatusBadRequest)
			return
		}
		codeCh <- code
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<html><body style=\"font-family:sans-serif;padding:2rem\">"+
			"<h2>Login concluído</h2><p>Pode fechar esta aba e voltar ao terminal.</p></body></html>")
	})

	ln, err := net.Listen("tcp", ":8100")
	if err != nil {
		log.Fatalf("listen on :8100 (the redirect_uri is registered on this port): %v", err)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	defer srv.Shutdown(context.Background())

	fmt.Println("Abra esta URL no navegador e faça login no Gov.br:")
	fmt.Println()
	fmt.Println("  " + loginURL)
	fmt.Println()
	if !*noOpen {
		if err := openBrowser(loginURL); err != nil {
			log.Printf("não consegui abrir o navegador automaticamente: %v", err)
		}
	}

	var code string
	select {
	case code = <-codeCh:
	case err := <-errCh:
		log.Fatalf("login failed: %v", err)
	case <-time.After(*timeout):
		log.Fatalf("timeout after %s waiting for the Gov.br login", *timeout)
	}

	tok, err := exchange(code, verifier)
	if err != nil {
		log.Fatalf("token exchange failed: %v", err)
	}
	printToken(tok, *out)
}

func buildAuthorizeURL(state, nonce, challenge, redirect, scope string) string {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirect},
		"scope":                 {scope},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	return authorizeURL + "?" + q.Encode()
}

func codeChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randomString(n int) (string, error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	for i := range buf {
		buf[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return string(buf), nil
}

func exchange(code, verifier string) (tokenResponse, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {clientID},
		"redirect_uri":  {redirectURI},
		"ambiente":      {ambiente},
		"code_verifier": {verifier},
	}
	return postForm(tokenURL, form)
}

func refreshToken(token string) (tokenResponse, error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {token},
		"client_id":     {clientID},
		"ambiente":      {ambiente},
	}
	return postForm(refreshURL, form)
}

func postForm(endpoint string, form url.Values) (tokenResponse, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	req.Header.Set("Accept", "*")

	resp, err := client.Do(req)
	if err != nil {
		return tokenResponse{}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return tokenResponse{}, err
	}

	var tok tokenResponse
	_ = json.Unmarshal(body, &tok)
	if tok.AccessToken == "" {
		msg := tok.ErrorDescription
		if msg == "" {
			msg = tok.Error
		}
		if msg == "" {
			// SEFAZ wraps unexpected failures in a list: [{id,message,field,detail}].
			var apiErrs []struct {
				Message string `json:"message"`
				Detail  string `json:"detail"`
			}
			if json.Unmarshal(body, &apiErrs) == nil && len(apiErrs) > 0 {
				msg = apiErrs[0].Message
				if apiErrs[0].Detail != "" {
					msg += " (" + apiErrs[0].Detail + ")"
				}
			}
		}
		if msg == "" {
			msg = truncate(string(body), 500)
		}
		if resp.StatusCode >= 500 {
			return tokenResponse{}, fmt.Errorf("HTTP %d: %s\n"+
				"dica: a SEFAZ devolve 500 genérico (erro ELMAH) quando o campo ambiente não é exatamente \"Producao\" "+
				"ou quando o redirect_uri não está registrado no Gov.br", resp.StatusCode, msg)
		}
		return tokenResponse{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
	}
	return tok, nil
}

func printToken(tok tokenResponse, out string) {
	if out != "" {
		if err := os.WriteFile(out, []byte(tok.AccessToken+"\n"), 0o600); err != nil {
			log.Fatalf("writing %s: %v", out, err)
		}
		fmt.Printf("access token salvo em %s\n", out)
	}

	fmt.Println()
	fmt.Println(tok.AccessToken)
	if tok.ExpiresIn > 0 {
		fmt.Printf("\nexpira em %s (em %s)\n", time.Duration(tok.ExpiresIn)*time.Second, time.Now().Add(time.Duration(tok.ExpiresIn)*time.Second).Format(time.RFC3339))
	}
	if tok.RefreshToken != "" {
		fmt.Println("\nrefresh token (guarde para renovar sem novo login):")
		fmt.Println(tok.RefreshToken)
	}
}

func openBrowser(u string) error {
	var cmd string
	switch runtime.GOOS {
	case "darwin":
		cmd = "open"
	case "windows":
		cmd = "rundll32"
		if err := exec.Command(cmd, "url.dll,FileProtocolHandler", u).Start(); err != nil {
			return err
		}
		return nil
	default:
		cmd = "xdg-open"
	}
	return exec.Command(cmd, u).Start()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
