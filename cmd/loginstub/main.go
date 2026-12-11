// loginstub is a small stand-in for an OpenID Connect provider, for running a
// service's signed-in pages on your own machine: start it beside the service
// (in docker compose, say), and the service's OIDC client signs in through it
// exactly as through the real provider.
//
// It is the authorization-code flow with PKCE, and no more:
//
//	GET  /.well-known/openid-configuration   where the rest is
//	GET  /authorize                           a page: "sign in as" — an admin, or someone with another role
//	POST /token                               the code (with its PKCE verifier) for an ID token
//	GET  /jwks                                the key ID tokens are signed with (EdDSA, made fresh at each start)
//
// No password and no account: you choose who you are. Two addresses, because
// the browser and the service's container may reach it by different names:
//
//	ISSUER       the issuer the service is told, and reaches it by (http://login:4444)
//	BROWSER_URL  where the browser is sent to sign in (http://localhost:4444)
//	PORT         the port to listen on (4444)
//
// The ID token carries sub, name, preferred_username and a role claim, signed
// EdDSA (Ed25519).
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// who are the people the page offers, by the role the provider gives them.
var who = []person{
	{Sub: "local-admin", Name: "Local Admin", Username: "admin", Role: "admin"},
	{Sub: "local-member", Name: "Local Member", Username: "member", Role: "member"},
}

type person struct{ Sub, Name, Username, Role string }

type grant struct {
	client, redirect, nonce, challenge string
	who                                person
	until                              time.Time
}

type stub struct {
	issuer, browser string
	key             ed25519.PrivateKey

	mu    sync.Mutex
	codes map[string]grant
}

func main() {
	s := newStub(env("ISSUER", "http://login:4444"), env("BROWSER_URL", "http://localhost:4444"))
	addr := ":" + env("PORT", "4444")
	log.Printf("loginstub: issuer %s, the browser signs in at %s/authorize", s.issuer, s.browser)
	log.Fatal(http.ListenAndServe(addr, s.mux()))
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return strings.TrimRight(v, "/")
	}
	return def
}

func newStub(issuer, browser string) *stub {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	return &stub{issuer: issuer, browser: browser, key: key, codes: map[string]grant{}}
}

func (s *stub) mux() *http.ServeMux {
	m := http.NewServeMux()
	m.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"issuer":                                s.issuer,
			"authorization_endpoint":                s.browser + "/authorize",
			"token_endpoint":                        s.issuer + "/token",
			"jwks_uri":                              s.issuer + "/jwks",
			"response_types_supported":              []string{"code"},
			"id_token_signing_alg_values_supported": []string{"EdDSA"},
			"code_challenge_methods_supported":      []string{"S256"},
		})
	})
	m.HandleFunc("GET /jwks", func(w http.ResponseWriter, r *http.Request) {
		pub := s.key.Public().(ed25519.PublicKey)
		writeJSON(w, map[string]any{"keys": []map[string]string{
			{"kty": "OKP", "crv": "Ed25519", "x": b64(pub), "kid": "stub", "alg": "EdDSA", "use": "sig"},
		}})
	})
	m.HandleFunc("GET /authorize", s.choose)
	m.HandleFunc("POST /authorize", s.chosen)
	m.HandleFunc("POST /token", s.token)
	return m
}

// choose is the page: who do you want to be? The request's own parameters
// ride along in the form.
func (s *stub) choose(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("response_type") != "code" || q.Get("client_id") == "" || q.Get("redirect_uri") == "" || q.Get("code_challenge_method") != "S256" {
		http.Error(w, "Not a sign-in this stub knows: it wants response_type=code, a client_id, a redirect_uri and an S256 code_challenge.", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = page.Execute(w, map[string]any{"Q": q, "Who": who})
}

// chosen makes a code for the person picked and sends the browser back.
func (s *stub) chosen(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f := r.PostForm
	var p *person
	for i := range who {
		if who[i].Sub == f.Get("who") {
			p = &who[i]
		}
	}
	back, err := url.Parse(f.Get("redirect_uri"))
	if p == nil || err != nil || f.Get("code_challenge") == "" {
		http.Error(w, "Choose someone.", http.StatusBadRequest)
		return
	}
	code := random()
	s.mu.Lock()
	s.codes[code] = grant{client: f.Get("client_id"), redirect: f.Get("redirect_uri"), nonce: f.Get("nonce"),
		challenge: f.Get("code_challenge"), who: *p, until: time.Now().Add(time.Minute)}
	s.mu.Unlock()
	q := back.Query()
	q.Set("code", code)
	q.Set("state", f.Get("state"))
	q.Set("iss", s.issuer)
	back.RawQuery = q.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

// token is the code for an ID token, once: the client, the redirect and the
// PKCE verifier must all match what the code was made for.
func (s *stub) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f := r.PostForm
	s.mu.Lock()
	g, ok := s.codes[f.Get("code")]
	delete(s.codes, f.Get("code"))
	s.mu.Unlock()
	sum := sha256.Sum256([]byte(f.Get("code_verifier")))
	if !ok || time.Now().After(g.until) || f.Get("grant_type") != "authorization_code" ||
		f.Get("client_id") != g.client || f.Get("redirect_uri") != g.redirect ||
		subtle.ConstantTimeCompare([]byte(b64(sum[:])), []byte(g.challenge)) != 1 {
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, map[string]string{"error": "invalid_grant"})
		return
	}
	now := time.Now().Unix()
	claims, _ := json.Marshal(map[string]any{
		"iss": s.issuer, "sub": g.who.Sub, "aud": g.client, "iat": now, "exp": now + 300, "nonce": g.nonce,
		"name": g.who.Name, "preferred_username": g.who.Username, "role": g.who.Role,
	})
	head := b64([]byte(`{"alg":"EdDSA","kid":"stub","typ":"JWT"}`))
	body := head + "." + b64(claims)
	writeJSON(w, map[string]any{"id_token": body + "." + b64(ed25519.Sign(s.key, []byte(body))), "token_type": "Bearer", "expires_in": 300})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func random() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return b64(b)
}

var page = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Sign in (local)</title>
<style>
body{font:16px/1.4 system-ui,sans-serif;background:#f4f4f2;color:#222;display:grid;place-items:center;min-height:100vh;margin:0}
main{background:#fff;border:1px solid #ddd;border-radius:10px;padding:24px;width:min(360px,90vw)}
h1{font-size:20px;margin:0 0 4px}p{color:#666;margin:0 0 16px;font-size:14px}
button{display:block;width:100%;text-align:left;padding:12px 14px;margin:8px 0;border:1px solid #ccc;border-radius:8px;background:#fafafa;font:inherit;cursor:pointer}
button:hover{background:#f0f0f0}small{color:#777}
</style></head><body><main>
<h1>Sign in to {{.Q.Get "client_id"}}</h1>
<p>A local stand-in sign-in. Nothing is checked: choose who to be.</p>
<form method="post" action="/authorize">
{{range $k, $v := .Q}}<input type="hidden" name="{{$k}}" value="{{index $v 0}}">{{end}}
{{range .Who}}<button name="who" value="{{.Sub}}">{{.Name}} <small>— {{.Role}}</small></button>{{end}}
</form></main></body></html>`))
