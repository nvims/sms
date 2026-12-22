package main

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/nvims/sms/internal/identity"
	"github.com/nvims/sms/internal/platform/oidctest"
)

// pageReply is what a page request returned. It is not an *http.Response, so
// there is no body left to close.
type pageReply struct {
	StatusCode int
	Header     http.Header
}

// page fetches a page and returns its status, headers and body.
func (e *signInEnv) page(path string, cookies ...*http.Cookie) (pageReply, string) {
	e.t.Helper()

	resp := e.do(http.MethodGet, e.app.URL+path, cookies, nil) //nolint:bodyclose // closed by do via t.Cleanup

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}

	return pageReply{StatusCode: resp.StatusCode, Header: resp.Header}, string(body)
}

func TestIntegrationPages(t *testing.T) {
	t.Parallel()

	e := newSignInEnv(t, "")

	// Signed out: the shared layout, with sign-in offered.
	resp, body := e.page("/")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("GET / = %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	for header, want := range map[string]string{
		"Content-Security-Policy": "default-src 'none'",
		"Cache-Control":           "no-store",
		"X-Content-Type-Options":  "nosniff",
	} {
		if !strings.Contains(resp.Header.Get(header), want) {
			t.Errorf("GET / %s = %q, want %q", header, resp.Header.Get(header), want)
		}
	}

	for _, want := range []string{
		`<html lang="en-AU">`, `href="/assets/app.css"`, `src="/assets/app.js"`, `href="#main"`,
		`<a href="/" aria-current="page">Home</a>`, `href="/auth/login"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("signed-out home page lacks %s", want)
		}
	}

	if strings.Contains(body, "Sign out") {
		t.Error("signed-out home page offers sign-out")
	}

	// Signed in, with a display name that tries to inject markup.
	e.idp.SetUser(oidctest.User{Subject: "synthetic-pages-1", Email: "pages@example.edu.au", Name: "<script>alert(1)</script>Page Tester"})

	signIn := e.signIn() //nolint:bodyclose // closed by do via t.Cleanup
	if signIn.StatusCode != http.StatusFound || signIn.Header.Get("Location") != "/" {
		t.Fatalf("sign-in = %d %q, want a redirect to /", signIn.StatusCode, signIn.Header.Get("Location"))
	}

	session := cookieNamed(signIn, identity.SessionCookie)

	_, body = e.page("/", session)
	if strings.Contains(body, "<script>alert(1)</script>") || !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;Page Tester") {
		t.Error("display name not escaped on the home page")
	}

	for _, want := range []string{`action="/auth/logout"`, "Sign out", "no roles yet"} {
		if !strings.Contains(body, want) {
			t.Errorf("signed-in home page lacks %q", want)
		}
	}

	if strings.Contains(body, `href="/auth/login"`) {
		t.Error("signed-in home page offers sign-in")
	}

	// The role shows once granted.
	if code := run(t.Context(), []string{"roles", "grant", e.idp.Issuer, "synthetic-pages-1", identity.RoleAdministrator},
		envWith(e.dbURL), io.Discard, io.Discard); code != 0 {
		t.Fatalf("sms roles grant = %d", code)
	}

	if _, body = e.page("/", session); !strings.Contains(body, "<strong>administrator</strong>") {
		t.Error("home page does not list the administrator role")
	}

	// The sign-out form's POST lands back on the home page, signed out.
	logout := e.do(http.MethodPost, e.app.URL+"/auth/logout", []*http.Cookie{session}, //nolint:bodyclose // closed by do via t.Cleanup
		http.Header{"Sec-Fetch-Site": {"same-origin"}})
	if logout.StatusCode != http.StatusSeeOther || logout.Header.Get("Location") != "/" {
		t.Errorf("POST /auth/logout = %d %q, want 303 to /", logout.StatusCode, logout.Header.Get("Location"))
	}

	if _, body = e.page("/", session); strings.Contains(body, "Sign out") {
		t.Error("home page still signed in after sign-out")
	}

	// Shared assets, and nothing else under /assets/.
	for path, want := range map[string]string{"/assets/app.css": "text/css", "/assets/app.js": "text/javascript"} {
		resp, _ := e.page(path)
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), want) ||
			resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("GET %s = %d %q", path, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}

	// The home page matches "/" only, not every path.
	for _, path := range []string{"/assets/secrets.txt", "/no-such-page"} {
		if resp, _ := e.page(path); resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, resp.StatusCode)
		}
	}

	// Break-glass pages use the same layout.
	_, body = e.page("/break-glass")
	if !strings.Contains(body, `href="/assets/app.css"`) || !strings.Contains(body, `src="/break-glass/assets/passkey.js" defer`) ||
		!strings.Contains(body, `data-passkey="login"`) {
		t.Error("break-glass page is not in the shared layout")
	}
}
