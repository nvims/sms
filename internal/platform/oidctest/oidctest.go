// Package oidctest is an in-process fake OpenID Connect provider for tests.
//
// It implements just enough of the authorization code flow (discovery, JWKS,
// authorize, token) to exercise sign-in end to end without external services.
// It checks what a real provider checks (client secret, redirect URI, PKCE
// verifier, single-use codes) and issues ES256-signed ID tokens for synthetic
// users. Tests can make it misbehave to prove the client rejects bad tokens.
package oidctest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// User is the synthetic person the provider signs in.
type User struct {
	Subject string
	Email   string
	Name    string
	// HD is the Google Workspace hosted domain; empty for none.
	HD string
}

// Provider is a running fake identity provider.
type Provider struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string

	srv  *httptest.Server
	key  *ecdsa.PrivateKey
	kid  string
	mu   sync.Mutex
	user User
	// Misbehaviour for the next token issued (reset after use).
	tamper       func(claims map[string]any)
	wrongKey     bool
	authorizeErr string
	codes        map[string]grant
}

type grant struct {
	challenge, nonce, redirect string
	user                       User
}

// New starts a provider for the given client redirect URL and stops it when
// the test ends.
func New(t testing.TB, redirectURL string) *Provider {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	p := &Provider{
		ClientID:     "sms-test-client",
		ClientSecret: "sms-test-secret-" + rand.Text(),
		RedirectURL:  redirectURL,
		key:          key,
		kid:          "test-key-1",
		user:         User{Subject: "synthetic-user-1", Email: "test.user@example.edu.au", Name: "Test User"},
		codes:        map[string]grant{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /jwks", p.jwks)
	mux.HandleFunc("GET /authorize", p.authorize)
	mux.HandleFunc("POST /token", p.token)

	p.srv = httptest.NewServer(mux)
	p.Issuer = p.srv.URL
	t.Cleanup(p.srv.Close)

	return p
}

// SetUser chooses who the next sign-ins are for.
func (p *Provider) SetUser(u User) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.user = u
}

// TamperNextToken changes the claims of the next ID token before signing.
func (p *Provider) TamperNextToken(f func(claims map[string]any)) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.tamper = f
}

// SignNextTokenWithWrongKey signs the next ID token with a key that is not
// in the published JWKS.
func (p *Provider) SignNextTokenWithWrongKey() {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.wrongKey = true
}

// FailNextAuthorize makes the next authorize request redirect back with
// ?error=code, as when the user cancels.
func (p *Provider) FailNextAuthorize(code string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.authorizeErr = code
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{
		"issuer":                                p.Issuer,
		"authorization_endpoint":                p.Issuer + "/authorize",
		"token_endpoint":                        p.Issuer + "/token",
		"jwks_uri":                              p.Issuer + "/jwks",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"ES256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
	})
}

func (p *Provider) jwks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: &p.key.PublicKey, KeyID: p.kid, Algorithm: string(jose.ES256), Use: "sig"},
	}})
}

func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	switch {
	case q.Get("client_id") != p.ClientID:
		http.Error(w, "unknown client_id", http.StatusBadRequest)

		return
	case q.Get("redirect_uri") != p.RedirectURL:
		http.Error(w, "redirect_uri not registered", http.StatusBadRequest)

		return
	case q.Get("response_type") != "code" || !strings.Contains(" "+q.Get("scope")+" ", " openid "):
		http.Error(w, "code flow with the openid scope is required", http.StatusBadRequest)

		return
	case q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "":
		http.Error(w, "PKCE with S256 is required", http.StatusBadRequest)

		return
	case q.Get("state") == "" || q.Get("nonce") == "":
		http.Error(w, "state and nonce are required", http.StatusBadRequest)

		return
	}

	back, _ := url.Parse(p.RedirectURL)
	v := url.Values{"state": {q.Get("state")}}

	p.mu.Lock()

	if p.authorizeErr != "" {
		v.Set("error", p.authorizeErr)
		p.authorizeErr = ""
	} else {
		code := rand.Text()
		p.codes[code] = grant{
			challenge: q.Get("code_challenge"), nonce: q.Get("nonce"),
			redirect: q.Get("redirect_uri"), user: p.user,
		}
		v.Set("code", code)
	}

	p.mu.Unlock()

	back.RawQuery = v.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)

		return
	}

	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}

	if id != p.ClientID || subtle.ConstantTimeCompare([]byte(secret), []byte(p.ClientSecret)) != 1 {
		tokenError(w, http.StatusUnauthorized, "invalid_client")

		return
	}

	p.mu.Lock()
	g, found := p.codes[r.PostForm.Get("code")]
	delete(p.codes, r.PostForm.Get("code")) // single use
	p.mu.Unlock()

	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))

	switch {
	case r.PostForm.Get("grant_type") != "authorization_code" || !found:
		tokenError(w, http.StatusBadRequest, "invalid_grant")

		return
	case r.PostForm.Get("redirect_uri") != g.redirect:
		tokenError(w, http.StatusBadRequest, "invalid_grant")

		return
	case base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge:
		tokenError(w, http.StatusBadRequest, "invalid_grant") // PKCE check failed

		return
	}

	idToken, err := p.idToken(g)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)

		return
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{
		"access_token": rand.Text(),
		"token_type":   "Bearer",
		"expires_in":   3600,
		"id_token":     idToken,
	})
}

func tokenError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func (p *Provider) idToken(g grant) (string, error) {
	now := time.Now()
	claims := map[string]any{
		"iss":   p.Issuer,
		"aud":   p.ClientID,
		"sub":   g.user.Subject,
		"iat":   now.Unix(),
		"exp":   now.Add(5 * time.Minute).Unix(),
		"nonce": g.nonce,
		"email": g.user.Email,
		"name":  g.user.Name,
	}
	if g.user.HD != "" {
		claims["hd"] = g.user.HD
	}

	p.mu.Lock()
	tamper, wrongKey := p.tamper, p.wrongKey
	p.tamper, p.wrongKey = nil, false
	p.mu.Unlock()

	if tamper != nil {
		tamper(claims)
	}

	key := p.key
	if wrongKey {
		var err error
		if key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
			return "", err
		}
	}

	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.ES256, Key: key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", p.kid),
	)
	if err != nil {
		return "", err
	}

	return jwt.Signed(signer).Claims(claims).Serialize() //nolint:misspell // go-jose API name
}
