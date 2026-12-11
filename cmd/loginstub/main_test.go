package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A client signs in through the stub the whole way, as an OIDC library
// would: discovery, the page, someone chosen, back with a code, the code and
// its PKCE verifier for an ID token, the token's signature checked against
// the JWKS, its claims read.
func TestAClientSignsInThroughTheStub(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()
	s := newStub(srv.URL, srv.URL)
	srv.Config.Handler = s.mux()
	// the browser does not follow the redirect back: the client has no server
	browser := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	var disc struct {
		Issuer                string `json:"issuer"`
		AuthorizationEndpoint string `json:"authorization_endpoint"`
		TokenEndpoint         string `json:"token_endpoint"`
		JwksURI               string `json:"jwks_uri"`
	}
	getJSON(t, srv.URL+"/.well-known/openid-configuration", &disc)
	if disc.Issuer != srv.URL || disc.AuthorizationEndpoint != srv.URL+"/authorize" {
		t.Fatalf("discovery: %+v", disc)
	}

	verifier := "a-verifier-long-enough-to-be-a-verifier-0123456789"
	sum := sha256.Sum256([]byte(verifier))
	ask := url.Values{
		"response_type": {"code"}, "client_id": {"example"}, "redirect_uri": {"http://app.test/callback"},
		"state": {"s1"}, "nonce": {"n1"}, "code_challenge": {b64(sum[:])}, "code_challenge_method": {"S256"},
	}
	res, err := browser.Get(disc.AuthorizationEndpoint + "?" + ask.Encode())
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("the page: %v %v", res, err)
	}
	res.Body.Close()

	// the admin chosen: sent back with a code
	form := url.Values{"who": {"local-admin"}}
	for k, v := range ask {
		form[k] = v
	}
	res, err = browser.PostForm(srv.URL+"/authorize", form)
	if err != nil || res.StatusCode != http.StatusFound {
		t.Fatalf("choosing: %v %v", res, err)
	}
	back, _ := url.Parse(res.Header.Get("Location"))
	if back.Host != "app.test" || back.Query().Get("state") != "s1" || back.Query().Get("iss") != srv.URL {
		t.Fatalf("back to %s", back)
	}
	code := back.Query().Get("code")

	// a wrong verifier is refused, and spends the code
	if got := s.tokenFor(t, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {"example"},
		"redirect_uri": {"http://app.test/callback"}, "code_verifier": {"wrong"}}); got != http.StatusBadRequest {
		t.Fatalf("a wrong verifier: %d", got)
	}

	// once more, and this time right
	res, _ = browser.PostForm(srv.URL+"/authorize", form)
	back, _ = url.Parse(res.Header.Get("Location"))
	code = back.Query().Get("code")
	res, err = http.PostForm(disc.TokenEndpoint, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"client_id": {"example"}, "redirect_uri": {"http://app.test/callback"}, "code_verifier": {verifier}})
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("token: %v %v", res, err)
	}
	var tok struct {
		IDToken string `json:"id_token"`
	}
	_ = json.NewDecoder(res.Body).Decode(&tok)
	res.Body.Close()

	var jwks struct {
		Keys []struct{ Kid, X string }
	}
	getJSON(t, disc.JwksURI, &jwks)
	parts := strings.Split(tok.IDToken, ".")
	if len(parts) != 3 || len(jwks.Keys) != 1 {
		t.Fatalf("token %q, keys %+v", tok.IDToken, jwks)
	}
	pub, _ := base64.RawURLEncoding.DecodeString(jwks.Keys[0].X)
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	if !ed25519.Verify(ed25519.PublicKey(pub), []byte(parts[0]+"."+parts[1]), sig) {
		t.Fatal("the signature does not check against the JWKS")
	}
	body, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims map[string]any
	_ = json.Unmarshal(body, &claims)
	if claims["iss"] != srv.URL || claims["aud"] != "example" || claims["nonce"] != "n1" ||
		claims["sub"] != "local-admin" || claims["preferred_username"] != "admin" || claims["role"] != "admin" {
		t.Fatalf("claims %v", claims)
	}

	// a code is good once
	if got := s.tokenFor(t, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {"example"},
		"redirect_uri": {"http://app.test/callback"}, "code_verifier": {verifier}}); got != http.StatusBadRequest {
		t.Errorf("a code used twice: %d", got)
	}
}

func getJSON(t *testing.T, u string, v any) {
	t.Helper()
	res, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}

func (s *stub) tokenFor(t *testing.T, form url.Values) int {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.mux().ServeHTTP(rec, req)
	return rec.Code
}
