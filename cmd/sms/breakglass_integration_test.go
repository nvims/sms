package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/identity"
	"github.com/nvims/sms/internal/platform/config"
	"github.com/nvims/sms/internal/platform/dbtest"
	"github.com/nvims/sms/internal/platform/logging"
	"github.com/nvims/sms/internal/platform/outbox"
	"github.com/nvims/sms/internal/platform/passkeytest"
)

// breakGlassEnv is the SMS with the break-glass administrator configured,
// a real database and a software passkey.
type breakGlassEnv struct {
	t         *testing.T
	pool      *pgxpool.Pool
	app       *httptest.Server
	publicURL string
	dbURL     string
	key       *passkeytest.Authenticator
	relay     *outbox.Relay
	logs      *bytes.Buffer
}

func newBreakGlassEnv(t *testing.T) *breakGlassEnv {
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

	var handler atomic.Pointer[http.Handler]

	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		(*handler.Load()).ServeHTTP(w, r)
	}))
	t.Cleanup(app.Close)

	// WebAuthn needs a host name, not an IP address: the "browser" is at
	// localhost, while the test's requests go straight to 127.0.0.1.
	u, _ := url.Parse(app.URL)
	publicURL := "http://localhost:" + u.Port()

	logs := &bytes.Buffer{}
	log := logging.New(logs, slog.LevelInfo)
	auditor := audit.New(pool, log)
	ids := identity.New(pool, auditor, log, identity.Options{PublicURL: publicURL})

	if err := ids.BreakGlassAvailable(); err != nil {
		t.Fatal(err)
	}

	h, err := newHandler(pool, ids, newCatalogue(pool, auditor, log, testRenderer(false)), testRenderer(false), auditor, testLimits(), log)
	if err != nil {
		t.Fatal(err)
	}

	handler.Store(&h)

	relay := outbox.NewRelay(pool, log, outbox.Options{})
	relay.Subscribe(audit.OutboxType, auditor.HandleOutbox)

	return &breakGlassEnv{
		t: t, pool: pool, app: app, publicURL: publicURL, dbURL: dbURL,
		key: passkeytest.New(t, publicURL), relay: relay, logs: logs,
	}
}

func (e *breakGlassEnv) getenv(k string) string {
	switch k {
	case config.EnvDatabaseURL:
		return e.dbURL
	case config.EnvPublicURL:
		return e.publicURL
	}

	return ""
}

func (e *breakGlassEnv) post(path string, body []byte, cookies []*http.Cookie, header http.Header) (reply, []byte) {
	e.t.Helper()

	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodPost, e.app.URL+path, bytes.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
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
	defer func() { _ = resp.Body.Close() }()

	b, _ := io.ReadAll(resp.Body)

	return reply{StatusCode: resp.StatusCode, cookies: resp.Cookies()}, b
}

// reply is what the tests need from a response whose body has been read
// and closed.
type reply struct {
	StatusCode int
	cookies    []*http.Cookie
}

func (r reply) cookie(name string) *http.Cookie {
	for _, c := range r.cookies {
		if c.Name == name {
			return c
		}
	}

	return nil
}

var enrolLink = regexp.MustCompile(`(http://\S+/break-glass/enrol)#token=(\S+)`)

// enrolLinkToken runs `sms breakglass enrol` and returns the link's token.
func (e *breakGlassEnv) enrolLinkToken() string {
	e.t.Helper()

	var out, errOut bytes.Buffer
	if code := run(e.t.Context(), []string{"breakglass", "enrol"}, e.getenv, &out, &errOut); code != 0 {
		e.t.Fatalf("sms breakglass enrol = %d: %s %s", code, out.String(), errOut.String())
	}

	m := enrolLink.FindStringSubmatch(out.String())
	if m == nil || m[1] != e.publicURL+"/break-glass/enrol" {
		e.t.Fatalf("no enrolment link for %s in:\n%s", e.publicURL, out.String())
	}

	return m[2]
}

// enrol registers e.key with the token and returns the finish response.
func (e *breakGlassEnv) enrol(token string) (reply, []byte) {
	e.t.Helper()

	body, _ := json.Marshal(map[string]string{"token": token})

	resp, opts := e.post("/break-glass/enrol/options", body, nil, nil)
	if resp.StatusCode != http.StatusOK {
		return resp, opts
	}

	ceremony := resp.cookie(identity.PasskeyCookie)

	cred, err := e.key.Create(opts)
	if err != nil {
		e.t.Fatal(err)
	}

	return e.post("/break-glass/enrol/finish", cred, []*http.Cookie{ceremony}, nil)
}

// signIn runs a passkey sign-in with e.key and returns the finish response.
func (e *breakGlassEnv) signIn() (reply, []byte) {
	e.t.Helper()

	resp, opts := e.post("/break-glass/login/options", nil, nil, nil)
	if resp.StatusCode != http.StatusOK {
		return resp, opts
	}

	assertion, err := e.key.Get(opts)
	if err != nil {
		e.t.Fatal(err)
	}

	return e.post("/break-glass/login/finish", assertion, []*http.Cookie{resp.cookie(identity.PasskeyCookie)}, nil)
}

func (e *breakGlassEnv) getMe(session *http.Cookie) (int, me) {
	e.t.Helper()

	req, _ := http.NewRequestWithContext(e.t.Context(), http.MethodGet, e.app.URL+"/me", nil)
	if session != nil {
		req.AddCookie(&http.Cookie{Name: session.Name, Value: session.Value}) //nolint:gosec // request cookie
	}

	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	var m me
	if resp.StatusCode == http.StatusOK {
		_ = json.NewDecoder(resp.Body).Decode(&m)
	}

	return resp.StatusCode, m
}

func (e *breakGlassEnv) auditCount(eventType, outcome, reason string) int {
	e.t.Helper()

	if _, err := e.relay.ProcessBatch(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}

	var n int
	if err := e.pool.QueryRow(e.t.Context(),
		"SELECT count(*) FROM audit.events WHERE event_type = $1 AND outcome = $2 AND reason = $3",
		eventType, outcome, reason).Scan(&n); err != nil {
		e.t.Fatal(err)
	}

	return n
}

func TestIntegrationBreakGlass(t *testing.T) {
	t.Parallel()

	e := newBreakGlassEnv(t)

	// The pages are served with a strict content security policy.
	for _, path := range []string{"/break-glass", "/break-glass/enrol"} {
		resp, err := client.Get(e.app.URL + path) //nolint:noctx // test
		if err != nil {
			t.Fatal(err)
		}

		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") ||
			!strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'self'") {
			t.Errorf("GET %s = %d %q, CSP %q", path, resp.StatusCode, resp.Header.Get("Content-Type"),
				resp.Header.Get("Content-Security-Policy"))
		}
	}

	for path, want := range map[string]int{
		"/break-glass/assets/passkey.js": http.StatusOK, "/break-glass/assets/passkey.css": http.StatusNotFound,
		"/break-glass/assets/secrets.txt": http.StatusNotFound,
	} {
		resp, err := client.Get(e.app.URL + path) //nolint:noctx // test
		if err != nil {
			t.Fatal(err)
		}

		_ = resp.Body.Close()

		if resp.StatusCode != want {
			t.Errorf("GET %s = %d, want %d", path, resp.StatusCode, want)
		}
	}

	// Nothing enrolled yet.
	if resp, _ := e.signIn(); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("sign-in before enrolment = %d, want 401", resp.StatusCode)
	}

	token := e.enrolLinkToken()

	if resp, body := e.enrol(token); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("enrol = %d %s\nlogs:\n%s", resp.StatusCode, body, e.logs)
	}

	// The link works once.
	if resp, _ := e.enrol(token); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("second use of the enrolment link = %d, want 401", resp.StatusCode)
	}

	resp, body := e.signIn()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("sign-in = %d %s\nlogs:\n%s", resp.StatusCode, body, e.logs)
	}

	session := resp.cookie(identity.SessionCookie)
	if session == nil || !session.Secure || !session.HttpOnly || session.MaxAge != int(identity.BreakGlassSessionTTL.Seconds()) {
		t.Fatalf("session cookie = %+v, want a short Secure HttpOnly session", session)
	}

	status, who := e.getMe(session)
	if status != http.StatusOK || strings.Join(who.Roles, ",") != identity.RoleAdministrator {
		t.Errorf("GET /me = %d %+v, want the administrator role", status, who)
	}

	// The stored passkey is the public key only, scoped to the relying party.
	var rpID string
	if err := e.pool.QueryRow(t.Context(), "SELECT rp_id FROM identity.passkeys").Scan(&rpID); err != nil || rpID != "localhost" {
		t.Errorf("passkey rp_id = %q, %v", rpID, err)
	}

	for _, want := range []struct{ typ, outcome, reason string }{
		{"permission.changed", "success", "role_granted"},
		{"record.created", "success", identity.ReasonBreakGlassEnrolment}, // link and passkey
		{"auth.sign_in", "success", identity.ReasonBreakGlass},
		{"auth.sign_in", "failure", identity.ReasonNoPasskey},
		{"record.created", "failure", identity.ReasonEnrolmentInvalid},
	} {
		if e.auditCount(want.typ, want.outcome, want.reason) == 0 {
			t.Errorf("no %s/%s/%s audit event", want.typ, want.outcome, want.reason)
		}
	}

	if !strings.Contains(e.logs.String(), `"level":"WARN","msg":"break-glass administrator signed in"`) {
		t.Error("break-glass sign-in was not logged as a warning")
	}

	// Reset removes the passkey and ends the session.
	var out bytes.Buffer
	if code := run(t.Context(), []string{"breakglass", "reset"}, e.getenv, &out, io.Discard); code != 0 ||
		!strings.Contains(out.String(), "removed 1") {
		t.Fatalf("sms breakglass reset = %d: %s", code, out.String())
	}

	if status, _ := e.getMe(session); status != http.StatusUnauthorized {
		t.Errorf("GET /me after reset = %d, want 401", status)
	}

	if resp, _ := e.signIn(); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("sign-in after reset = %d, want 401", resp.StatusCode)
	}

	if e.auditCount("record.deleted", "success", identity.ReasonBreakGlassReset) != 1 ||
		e.auditCount("auth.sign_out", "success", identity.ReasonBreakGlassReset) != 1 {
		t.Error("reset is missing from the audit trail")
	}
}

func TestIntegrationBreakGlassRejects(t *testing.T) {
	t.Parallel()

	e := newBreakGlassEnv(t)

	// A link that has expired.
	expired := e.enrolLinkToken()
	if _, err := e.pool.Exec(t.Context(), "UPDATE identity.passkey_enrolments SET expires_at = now() - interval '1 second'"); err != nil {
		t.Fatal(err)
	}

	if resp, _ := e.enrol(expired); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("expired link = %d, want 401", resp.StatusCode)
	}

	// A registration made on another site (phishing) is refused, and the
	// link stays usable for a genuine retry.
	token := e.enrolLinkToken()
	e.key.Origin = "http://localhost.evil.example"

	if resp, _ := e.enrol(token); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("enrolment from another origin = %d, want 401", resp.StatusCode)
	}

	// So is a passkey registered without the PIN or biometric check: the
	// break-glass account must be multi-factor.
	e.key.Origin = e.publicURL
	e.key.UserVerified = false

	if resp, _ := e.enrol(token); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("enrolment without user verification = %d, want 401", resp.StatusCode)
	}

	e.key.UserVerified = true

	if resp, body := e.enrol(token); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("genuine retry with the same link = %d %s", resp.StatusCode, body)
	}

	signInFails := func(name, reason string) {
		t.Helper()

		before := e.auditCount("auth.sign_in", "failure", reason)

		resp, _ := e.signIn()
		if resp.StatusCode != http.StatusUnauthorized || resp.cookie(identity.SessionCookie) != nil {
			t.Errorf("%s: sign-in = %d, want 401 and no session", name, resp.StatusCode)
		}

		if e.auditCount("auth.sign_in", "failure", reason) != before+1 {
			t.Errorf("%s: no auth.sign_in failure with reason %s", name, reason)
		}
	}

	e.key.Origin = "http://localhost.evil.example"
	signInFails("sign-in from another origin", identity.ReasonPasskeyInvalid)

	e.key.Origin = e.publicURL
	e.key.UserVerified = false
	signInFails("no PIN or biometric", identity.ReasonPasskeyInvalid)

	e.key.UserVerified = true
	e.key.SignNextWithWrongKey()
	signInFails("signature from an unknown key", identity.ReasonPasskeyInvalid)

	// A ceremony is single use: replaying a captured sign-in fails.
	optResp, opts := e.post("/break-glass/login/options", nil, nil, nil)
	ceremony := optResp.cookie(identity.PasskeyCookie)

	assertion, err := e.key.Get(opts)
	if err != nil {
		t.Fatal(err)
	}

	if resp, _ := e.post("/break-glass/login/finish", assertion, []*http.Cookie{ceremony}, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("genuine sign-in = %d", resp.StatusCode)
	}

	if resp, _ := e.post("/break-glass/login/finish", assertion, []*http.Cookie{ceremony}, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("replayed sign-in = %d, want 401", resp.StatusCode)
	}

	// No ceremony cookie at all.
	if resp, _ := e.post("/break-glass/login/finish", assertion, nil, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("sign-in without the ceremony cookie = %d, want 401", resp.StatusCode)
	}

	// Cross-site requests are refused before reaching the handler.
	if resp, _ := e.post("/break-glass/login/options", nil, nil, http.Header{"Sec-Fetch-Site": {"cross-site"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site POST = %d, want 403", resp.StatusCode)
	}

	// Oversized bodies are refused.
	if resp, _ := e.post("/break-glass/login/finish", bytes.Repeat([]byte(" "), maxRequestBody+1), nil, nil); resp.StatusCode < 400 || resp.StatusCode >= 500 {
		t.Errorf("oversized body = %d, want a 4xx", resp.StatusCode)
	}

	// A signature counter going backwards suggests a cloned key: refused,
	// and the passkey stays refused until it is reset and re-enrolled.
	e.key.RewindCounter()
	signInFails("cloned key", identity.ReasonPasskeyCloned)
	signInFails("after a clone warning", identity.ReasonPasskeyCloned)

	var flagged bool
	if err := e.pool.QueryRow(t.Context(), "SELECT clone_warning FROM identity.passkeys").Scan(&flagged); err != nil || !flagged {
		t.Errorf("clone_warning = %v, %v; want true", flagged, err)
	}

	if code := run(t.Context(), []string{"breakglass", "reset"}, e.getenv, io.Discard, io.Discard); code != 0 {
		t.Fatalf("reset = %d", code)
	}

	e.key = passkeytest.New(t, e.publicURL)
	if resp, _ := e.enrol(e.enrolLinkToken()); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("re-enrol = %d", resp.StatusCode)
	}

	if resp, _ := e.signIn(); resp.StatusCode != http.StatusNoContent {
		t.Errorf("sign-in with the new passkey = %d", resp.StatusCode)
	}
}

func TestIntegrationBreakGlassNotConfigured(t *testing.T) {
	t.Parallel()

	pool := dbtest.Migrated(t)
	log := slog.New(slog.DiscardHandler)
	auditor := audit.New(pool, log)

	// No public URL; and an IP address, which WebAuthn cannot use.
	for _, publicURL := range []string{"", "http://127.0.0.1:8080"} {
		ids := identity.New(pool, auditor, log, identity.Options{PublicURL: publicURL})
		if ids.BreakGlassAvailable() == nil {
			t.Errorf("public URL %q: break-glass reported available", publicURL)
		}

		h, err := newHandler(pool, ids, newCatalogue(pool, auditor, log, testRenderer(false)), testRenderer(false), auditor, testLimits(), log)
		if err != nil {
			t.Fatal(err)
		}

		srv := httptest.NewServer(h)

		for _, path := range []string{"/break-glass/login/options", "/break-glass/login/finish"} {
			body := `{"id":"x","type":"public-key","response":{}}`

			resp, err := client.Post(srv.URL+path, "application/json", strings.NewReader(body)) //nolint:noctx // test
			if err != nil {
				t.Fatal(err)
			}

			_ = resp.Body.Close()

			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Errorf("public URL %q: POST %s = %d, want 503", publicURL, path, resp.StatusCode)
			}
		}

		srv.Close()
	}

	// The command line says why it cannot make a link.
	var errOut bytes.Buffer

	getenv := func(k string) string {
		if k == config.EnvDatabaseURL {
			return dbtest.EmptyURL(t)
		}

		return ""
	}
	if code := run(t.Context(), []string{"breakglass", "enrol"}, getenv, io.Discard, &errOut); code != 1 ||
		!strings.Contains(errOut.String(), "SMS_PUBLIC_URL") {
		t.Errorf("enrol without public URL = %d: %s", code, errOut.String())
	}
}
