package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/identity"
	"github.com/nvims/sms/internal/platform/config"
	"github.com/nvims/sms/internal/platform/dbtest"
	"github.com/nvims/sms/internal/platform/logging"
	"github.com/nvims/sms/internal/platform/oidctest"
	"github.com/nvims/sms/internal/platform/outbox"
)

// signInEnv is the SMS wired to a fake identity provider and a real database.
type signInEnv struct {
	t     *testing.T
	pool  *pgxpool.Pool
	app   *httptest.Server
	idp   *oidctest.Provider
	relay *outbox.Relay
	logs  *bytes.Buffer
	dbURL string
}

func newSignInEnv(t *testing.T, hostedDomain string) *signInEnv {
	t.Helper()

	dbURL := dbtest.EmptyURL(t)
	if code := run(t.Context(), []string{"migrate"}, envWith(dbURL), io.Discard, io.Discard); code != 0 {
		t.Fatalf("sms migrate = %d", code)
	}

	pool, err := pgxpool.New(t.Context(), dbURL)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(pool.Close)

	// The app's URL must exist before the provider (its redirect URL), and
	// the provider before the app's handler (its issuer).
	var handler atomic.Pointer[http.Handler]

	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		(*handler.Load()).ServeHTTP(w, r)
	}))
	t.Cleanup(app.Close)

	idp := oidctest.New(t, app.URL+"/auth/callback")

	logs := &bytes.Buffer{}
	log := logging.New(logs, slog.LevelInfo)
	auditor := audit.New(pool, log)
	pages := testRenderer(true)
	ids := identity.New(pool, auditor, log, identity.Options{OIDC: &identity.OIDCOptions{
		Issuer:       idp.Issuer,
		ClientID:     idp.ClientID,
		ClientSecret: idp.ClientSecret,
		RedirectURL:  idp.RedirectURL,
		HostedDomain: hostedDomain,
	}, Pages: pages})

	h, err := newHandler(pool, newModules(pool, ids, auditor, log, pages), pages, auditor, testLimits(), log)
	if err != nil {
		t.Fatal(err)
	}

	handler.Store(&h)

	relay := outbox.NewRelay(pool, log, outbox.Options{})
	relay.Subscribe(audit.OutboxType, auditor.HandleOutbox)

	return &signInEnv{t: t, pool: pool, app: app, idp: idp, relay: relay, logs: logs, dbURL: dbURL}
}

func envWith(dbURL string) func(string) string {
	return func(k string) string {
		if k == config.EnvDatabaseURL {
			return dbURL
		}

		return ""
	}
}

// client never follows redirects and keeps no cookies: the tests carry
// cookies by hand, like a browser would, to see exactly what is sent.
var client = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (e *signInEnv) do(method, url string, cookies []*http.Cookie, header http.Header) *http.Response {
	e.t.Helper()

	req, err := http.NewRequestWithContext(e.t.Context(), method, url, nil)
	if err != nil {
		e.t.Fatal(err)
	}

	for _, c := range cookies {
		req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value}) //nolint:gosec // request cookie: attributes do not apply
	}

	for k, v := range header {
		req.Header[k] = v
	}

	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}

	e.t.Cleanup(func() { _ = resp.Body.Close() })

	return resp
}

func cookieNamed(resp *http.Response, name string) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return c
		}
	}

	return nil
}

// startSignIn runs /auth/login and the provider's authorize step. It returns
// the callback URL the provider redirects to and the login cookie.
func (e *signInEnv) startSignIn() (string, *http.Cookie) {
	e.t.Helper()

	login := e.do(http.MethodGet, e.app.URL+"/auth/login", nil, nil) //nolint:bodyclose // closed by do via t.Cleanup
	if login.StatusCode != http.StatusFound {
		e.t.Fatalf("GET /auth/login = %d", login.StatusCode)
	}

	bound := cookieNamed(login, identity.LoginCookie)
	if bound == nil || !bound.Secure || !bound.HttpOnly || bound.SameSite != http.SameSiteLaxMode || bound.Path != "/" {
		e.t.Fatalf("login cookie = %+v, want Secure, HttpOnly, SameSite=Lax, Path=/", bound)
	}

	authorize := e.do(http.MethodGet, login.Header.Get("Location"), nil, nil) //nolint:bodyclose // closed by do via t.Cleanup
	if authorize.StatusCode != http.StatusFound {
		body, _ := io.ReadAll(authorize.Body)
		e.t.Fatalf("provider authorize = %d: %s", authorize.StatusCode, body)
	}

	return authorize.Header.Get("Location"), bound
}

// signIn runs the whole flow and returns the callback response.
func (e *signInEnv) signIn() *http.Response {
	e.t.Helper()

	callback, bound := e.startSignIn()

	return e.do(http.MethodGet, callback, []*http.Cookie{bound}, nil)
}

type me struct {
	UserID      string   `json:"user_id"`
	Email       string   `json:"email"`
	Roles       []string `json:"roles"`
	Permissions []string `json:"permissions"`
}

func (e *signInEnv) getMe(session *http.Cookie) (int, me) {
	e.t.Helper()

	var cookies []*http.Cookie
	if session != nil {
		cookies = []*http.Cookie{session}
	}

	resp := e.do(http.MethodGet, e.app.URL+"/me", cookies, nil) //nolint:bodyclose // closed by do via t.Cleanup

	var m me
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
			e.t.Fatal(err)
		}
	}

	return resp.StatusCode, m
}

func (e *signInEnv) auditCount(eventType, outcome, reason string) int {
	e.t.Helper()

	var n int

	err := e.pool.QueryRow(e.t.Context(),
		"SELECT count(*) FROM audit.events WHERE event_type = $1 AND outcome = $2 AND reason = $3",
		eventType, outcome, reason).Scan(&n)
	if err != nil {
		e.t.Fatal(err)
	}

	return n
}

func TestIntegrationSignInFlow(t *testing.T) {
	t.Parallel()

	e := newSignInEnv(t, "")

	// Not signed in yet.
	if status, _ := e.getMe(nil); status != http.StatusUnauthorized {
		t.Fatalf("GET /me signed out = %d, want 401", status)
	}

	resp := e.signIn() //nolint:bodyclose // closed by do via t.Cleanup
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/" {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("callback = %d %q: %s\nlogs:\n%s", resp.StatusCode, resp.Header.Get("Location"), body, e.logs)
	}

	session := cookieNamed(resp, identity.SessionCookie)
	if session == nil || !session.Secure || !session.HttpOnly || session.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie = %+v", session)
	}

	if cleared := cookieNamed(resp, identity.LoginCookie); cleared == nil || cleared.MaxAge >= 0 {
		t.Errorf("login cookie not cleared: %+v", cleared)
	}

	// Signed in, but no roles: deny by default.
	status, who := e.getMe(session)
	if status != http.StatusOK || who.Email != "test.user@example.edu.au" || len(who.Roles) != 0 || len(who.Permissions) != 0 {
		t.Fatalf("GET /me = %d %+v", status, who)
	}

	// The database holds the SHA-256 of the session token, not the token.
	var hashed, raw int
	if err := e.pool.QueryRow(t.Context(),
		`SELECT count(*) FILTER (WHERE token_hash = sha256(convert_to($1, 'UTF8'))),
		        count(*) FILTER (WHERE token_hash = convert_to($1, 'UTF8'))
		 FROM identity.sessions`, session.Value).Scan(&hashed, &raw); err != nil || hashed != 1 || raw != 0 {
		t.Errorf("session storage: %d hashed and %d raw matches (err %v); want 1 and 0", hashed, raw, err)
	}

	// Grant a role, keyed on issuer + subject, from the command line.
	var out bytes.Buffer
	if code := run(t.Context(), []string{"roles", "grant", e.idp.Issuer, "synthetic-user-1", identity.RoleAdministrator},
		envWith(e.dbURL), &out, io.Discard); code != 0 {
		t.Fatalf("sms roles grant = %d: %s", code, out.String())
	}

	status, who = e.getMe(session)
	if status != http.StatusOK || strings.Join(who.Roles, ",") != "administrator" ||
		strings.Join(who.Permissions, ",") != "catalogue:manage,catalogue:read,identity:roles:manage,identity:users:read,students:manage,students:read" {
		t.Errorf("after grant: GET /me = %d %+v", status, who)
	}

	out.Reset()

	if code := run(t.Context(), []string{"users"}, envWith(e.dbURL), &out, io.Discard); code != 0 ||
		!strings.Contains(out.String(), "synthetic-user-1") || !strings.Contains(out.String(), "administrator") {
		t.Errorf("sms users = %d:\n%s", code, out.String())
	}

	// A cross-site POST is refused (CSRF), a same-origin one signs out.
	crossSite := e.do(http.MethodPost, e.app.URL+"/auth/logout", []*http.Cookie{session}, //nolint:bodyclose // closed by do via t.Cleanup
		http.Header{"Sec-Fetch-Site": {"cross-site"}})
	if crossSite.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site POST /auth/logout = %d, want 403", crossSite.StatusCode)
	}

	logout := e.do(http.MethodPost, e.app.URL+"/auth/logout", []*http.Cookie{session}, //nolint:bodyclose // closed by do via t.Cleanup
		http.Header{"Sec-Fetch-Site": {"same-origin"}})
	if logout.StatusCode != http.StatusSeeOther || logout.Header.Get("Location") != "/" {
		t.Fatalf("POST /auth/logout = %d", logout.StatusCode)
	}

	if c := cookieNamed(logout, identity.SessionCookie); c == nil || c.MaxAge >= 0 {
		t.Errorf("session cookie not cleared: %+v", c)
	}

	if status, _ := e.getMe(session); status != http.StatusUnauthorized {
		t.Errorf("GET /me with the ended session = %d, want 401", status)
	}

	// Everything above is in the audit trail.
	if _, err := e.relay.ProcessBatch(t.Context()); err != nil {
		t.Fatal(err)
	}

	for _, want := range []struct{ typ, outcome, reason string }{
		{"auth.sign_in", "success", ""},
		{"permission.changed", "success", "role_granted"},
		{"auth.sign_out", "success", ""},
		{"access.denied", "denied", identity.ReasonNotSignedIn},
	} {
		if e.auditCount(want.typ, want.outcome, want.reason) == 0 {
			t.Errorf("no %s/%s/%q audit event", want.typ, want.outcome, want.reason)
		}
	}
}

func TestIntegrationSignInRejects(t *testing.T) {
	t.Parallel()

	e := newSignInEnv(t, "")

	tests := []struct {
		name   string
		setup  func()
		run    func() *http.Response
		reason string
	}{
		{
			name:   "provider error (user cancelled)",
			setup:  func() { e.idp.FailNextAuthorize("access_denied") },
			reason: identity.ReasonProviderError,
		},
		{
			name: "state from another browser (login CSRF)",
			run: func() *http.Response {
				callback, _ := e.startSignIn()
				_, other := e.startSignIn()

				return e.do(http.MethodGet, callback, []*http.Cookie{other}, nil)
			},
			reason: identity.ReasonStateMismatch,
		},
		{
			name: "no login cookie",
			run: func() *http.Response {
				callback, _ := e.startSignIn()

				return e.do(http.MethodGet, callback, nil, nil)
			},
			reason: identity.ReasonStateMismatch,
		},
		{
			name: "replayed callback",
			run: func() *http.Response {
				callback, bound := e.startSignIn()
				if first := e.do(http.MethodGet, callback, []*http.Cookie{bound}, nil); first.StatusCode != http.StatusFound {
					t.Fatalf("first callback = %d", first.StatusCode)
				}

				return e.do(http.MethodGet, callback, []*http.Cookie{bound}, nil)
			},
			reason: identity.ReasonUnknownState,
		},
		{
			name:   "nonce mismatch (token replay)",
			setup:  func() { e.idp.TamperNextToken(func(c map[string]any) { c["nonce"] = "someone-elses-nonce" }) },
			reason: identity.ReasonNonceMismatch,
		},
		{
			name:   "signed with an unknown key",
			setup:  e.idp.SignNextTokenWithWrongKey,
			reason: identity.ReasonIDTokenInvalid,
		},
		{
			name:   "token for another client",
			setup:  func() { e.idp.TamperNextToken(func(c map[string]any) { c["aud"] = "another-client" }) },
			reason: identity.ReasonIDTokenInvalid,
		},
		{
			name:   "token from another issuer",
			setup:  func() { e.idp.TamperNextToken(func(c map[string]any) { c["iss"] = "https://evil.example" }) },
			reason: identity.ReasonIDTokenInvalid,
		},
		{
			name: "expired token",
			setup: func() {
				e.idp.TamperNextToken(func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() })
			},
			reason: identity.ReasonIDTokenInvalid,
		},
	}

	for _, tt := range tests {
		if tt.setup != nil {
			tt.setup()
		}

		var resp *http.Response
		if tt.run != nil {
			resp = tt.run() //nolint:bodyclose // closed by do via t.Cleanup
		} else {
			resp = e.signIn() //nolint:bodyclose // closed by do via t.Cleanup
		}

		if resp.StatusCode != http.StatusUnauthorized || cookieNamed(resp, identity.SessionCookie) != nil {
			t.Errorf("%s: callback = %d with session cookie %v, want 401 and none",
				tt.name, resp.StatusCode, cookieNamed(resp, identity.SessionCookie))

			continue
		}

		if body, _ := io.ReadAll(resp.Body); !strings.Contains(string(body), "sign-in failed") {
			t.Errorf("%s: body %q should say only that sign-in failed", tt.name, body)
		}

		if e.auditCount("auth.sign_in", "failure", tt.reason) == 0 {
			t.Errorf("%s: no auth.sign_in failure with reason %q in the audit trail", tt.name, tt.reason)
		}
	}

	// The provider still works normally afterwards.
	if resp := e.signIn(); resp.StatusCode != http.StatusFound { //nolint:bodyclose // closed by do via t.Cleanup
		t.Errorf("normal sign-in after the failures = %d", resp.StatusCode)
	}
}

func TestIntegrationHostedDomain(t *testing.T) {
	t.Parallel()

	e := newSignInEnv(t, "rto.edu.au")

	for _, tt := range []struct {
		hd     string
		wantOK bool
	}{
		{"rto.edu.au", true},
		{"RTO.edu.au", true},
		{"other-rto.edu.au", false},
		{"", false}, // an ordinary Google account has no hd claim
	} {
		e.idp.SetUser(oidctest.User{Subject: "user-" + tt.hd, Email: "u@example.edu.au", HD: tt.hd})

		resp := e.signIn() //nolint:bodyclose // closed by do via t.Cleanup
		if got := resp.StatusCode == http.StatusFound; got != tt.wantOK {
			t.Errorf("hd %q: callback = %d, want signed in = %v", tt.hd, resp.StatusCode, tt.wantOK)
		}
	}

	if e.auditCount("auth.sign_in", "failure", identity.ReasonDomainNotAllowed) != 2 {
		t.Errorf("want 2 domain_not_allowed failures in the audit trail")
	}
}

func TestIntegrationSignInNotConfigured(t *testing.T) {
	t.Parallel()

	pool := dbtest.Migrated(t)
	log := slog.New(slog.DiscardHandler)
	auditor := audit.New(pool, log)

	h, err := newHandler(pool, newModules(pool, identity.New(pool, auditor, log, identity.Options{}), auditor, log, testRenderer(false)), testRenderer(false), auditor, testLimits(), log)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(h)
	defer srv.Close()

	resp, err := client.Get(srv.URL + "/auth/login") //nolint:noctx // test
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("GET /auth/login without OIDC = %d, want 503", resp.StatusCode)
	}
}
