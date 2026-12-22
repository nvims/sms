package web_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/platform/web"
)

var testPage = fstest.MapFS{
	"page.html": {Data: []byte(`{{define "main"}}<p id="content">{{.}}</p>{{end}}`)},
}

func newRenderer(t *testing.T, opts web.Options) *web.Renderer {
	t.Helper()

	r, err := web.New(opts)
	if err != nil {
		t.Fatal(err)
	}

	return r
}

func render(t *testing.T, r *web.Renderer, p web.Page) string {
	t.Helper()

	tmpl, err := r.Parse(testPage, "page.html")
	if err != nil {
		t.Fatal(err)
	}

	resp, err := tmpl.Render(t.Context(), http.StatusOK, p)
	if err != nil {
		t.Fatal(err)
	}

	return string(resp.Body())
}

func TestNavigationFollowsPermissions(t *testing.T) {
	t.Parallel()

	r := newRenderer(t, web.Options{SignInURL: "/auth/login", SignOutURL: "/auth/logout", Nav: []web.NavItem{
		{Label: "Home", Href: "/", Permission: api.PermissionPublic},
		{Label: "My courses", Href: "/courses", Permission: api.PermissionSignedIn},
		{Label: "Users", Href: "/users", Permission: "identity:users:read"},
	}})

	has := func(perms ...string) func(string) bool {
		return func(p string) bool {
			for _, q := range perms {
				if p == q {
					return true
				}
			}

			return false
		}
	}

	tests := []struct {
		name   string
		viewer *web.Viewer
		want   []string
		absent []string
	}{
		{
			name:   "signed out",
			want:   []string{">Home<", `href="/auth/login"`},
			absent: []string{"My courses", "Users", "Sign out"},
		},
		{
			name:   "signed in, no roles",
			viewer: web.NewViewer("Sam", has()),
			want:   []string{">Home<", "My courses", "Sign out", `action="/auth/logout"`},
			absent: []string{">Users<", `href="/auth/login"`},
		},
		{
			name:   "signed in with the permission",
			viewer: web.NewViewer("Sam", has("identity:users:read")),
			want:   []string{">Home<", "My courses", ">Users<"},
		},
		{
			name:   "signed in, no permission function",
			viewer: web.NewViewer("Sam", nil),
			absent: []string{">Users<"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body := render(t, r, web.Page{Title: "Test", Path: "/courses", Viewer: tt.viewer})

			for _, w := range tt.want {
				if !strings.Contains(body, w) {
					t.Errorf("page lacks %s", w)
				}
			}

			for _, a := range tt.absent {
				if strings.Contains(body, a) {
					t.Errorf("page has %s", a)
				}
			}
		})
	}
}

func TestCurrentLinkIsMarked(t *testing.T) {
	t.Parallel()

	r := newRenderer(t, web.Options{Nav: []web.NavItem{
		{Label: "Home", Href: "/", Permission: api.PermissionPublic},
		{Label: "Help", Href: "/help", Permission: api.PermissionPublic},
	}})

	body := render(t, r, web.Page{Title: "Help", Path: "/help"})

	if !strings.Contains(body, `<a href="/help" aria-current="page">Help</a>`) || strings.Contains(body, `<a href="/" aria-current`) {
		t.Errorf("current link not marked correctly:\n%s", body)
	}
}

func TestNoSignInLinkWhenNotConfigured(t *testing.T) {
	t.Parallel()

	body := render(t, newRenderer(t, web.Options{}), web.Page{Title: "Home"})
	if strings.Contains(body, "Sign in") {
		t.Error("sign-in link shown although sign-in is not configured")
	}
}

func TestEscaping(t *testing.T) {
	t.Parallel()

	r := newRenderer(t, web.Options{})
	evil := `<script>alert("x")</script>`

	body := render(t, r, web.Page{
		Title:  evil,
		Viewer: web.NewViewer(evil, nil),
		Data:   evil,
	})

	if strings.Contains(body, evil) {
		t.Errorf("unescaped markup in page:\n%s", body)
	}

	if strings.Count(body, "&lt;script&gt;") != 3 {
		t.Errorf("want the title, the viewer's name and the content escaped:\n%s", body)
	}
}

func TestLayout(t *testing.T) {
	t.Parallel()

	body := render(t, newRenderer(t, web.Options{}), web.Page{
		Title: "Courses", Scripts: []string{"/courses/assets/courses.js"}, Data: "hello",
	})

	for _, want := range []string{
		"<!DOCTYPE html>", `<html lang="en-AU">`, `name="viewport"`, `name="color-scheme"`, //nolint:misspell // the HTML attribute value
		"<title>Courses · NVIMS SMS</title>",
		`<link rel="stylesheet" href="/assets/app.css">`, `<script src="/assets/app.js"></script>`,
		`<script src="/courses/assets/courses.js" defer></script>`,
		`<a class="skip-link" href="#main">`, `<main id="main"`, `<p id="content">hello</p>`,
		`id="theme-toggle"`, "<footer",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("layout lacks %s", want)
		}
	}

	// No inline script or style: the CSP forbids them.
	if strings.Contains(body, "<script>") || strings.Contains(body, "<style") || strings.Contains(body, " style=") {
		t.Errorf("layout has inline script or style:\n%s", body)
	}
}

func TestNewRejectsBadNavigation(t *testing.T) {
	t.Parallel()

	for _, n := range []web.NavItem{
		{Label: "No permission", Href: "/x"},
		{Label: "Blank permission", Href: "/x", Permission: "  "},
		{Label: "Off site", Href: "https://example.com/", Permission: api.PermissionPublic},
		{Href: "/x", Permission: api.PermissionPublic},
	} {
		if _, err := web.New(web.Options{Nav: []web.NavItem{n}}); err == nil {
			t.Errorf("New accepted %+v", n)
		}
	}
}

func TestParseNeedsMain(t *testing.T) {
	t.Parallel()

	r := newRenderer(t, web.Options{})

	_, err := r.Parse(fstest.MapFS{"x.html": {Data: []byte(`{{define "other"}}x{{end}}`)}}, "x.html")
	if err == nil {
		t.Error("Parse accepted a page with no main template")
	}
}

func TestRenderErrorWritesNothing(t *testing.T) {
	t.Parallel()

	r := newRenderer(t, web.Options{})

	tmpl, err := r.Parse(fstest.MapFS{"x.html": {Data: []byte(`{{define "main"}}{{.Missing}}{{end}}`)}}, "x.html")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := tmpl.Render(t.Context(), http.StatusOK, web.Page{Title: "x", Data: struct{}{}}); err == nil {
		t.Error("Render succeeded with a broken template")
	}
}

func TestPageHeaders(t *testing.T) {
	t.Parallel()

	tmpl, err := newRenderer(t, web.Options{}).Parse(testPage, "page.html")
	if err != nil {
		t.Fatal(err)
	}

	resp, err := tmpl.Render(t.Context(), http.StatusOK, web.Page{Title: "x"})
	if err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	if err := resp.Write(w); err != nil {
		t.Fatal(err)
	}

	for header, want := range map[string]string{
		"Content-Type":               "text/html; charset=utf-8",
		"Content-Security-Policy":    web.ContentSecurityPolicy,
		"Cache-Control":              "no-store",
		"X-Content-Type-Options":     "nosniff",
		"Referrer-Policy":            "no-referrer",
		"Cross-Origin-Opener-Policy": "same-origin",
	} {
		if got := w.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}

	if !strings.Contains(web.ContentSecurityPolicy, "default-src 'none'") ||
		!strings.Contains(web.ContentSecurityPolicy, "frame-ancestors 'none'") ||
		strings.Contains(web.ContentSecurityPolicy, "unsafe") {
		t.Errorf("CSP too loose: %s", web.ContentSecurityPolicy)
	}
}

func TestGetAsset(t *testing.T) {
	t.Parallel()

	r := newRenderer(t, web.Options{})

	for name, want := range map[api.GetAssetParamsName]string{api.AppCss: "text/css", api.AppJs: "text/javascript"} {
		resp, err := r.GetAsset(t.Context(), api.GetAssetRequestObject{Name: name})
		if err != nil {
			t.Fatal(err)
		}

		w := httptest.NewRecorder()
		if err := resp.VisitGetAssetResponse(w); err != nil {
			t.Fatal(err)
		}

		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), want) ||
			w.Header().Get("Cache-Control") != "no-cache" || w.Body.Len() == 0 {
			t.Errorf("%s = %d %q %q (%d bytes)", name, w.Code, w.Header().Get("Content-Type"),
				w.Header().Get("Cache-Control"), w.Body.Len())
		}

		if w.Header().Get("Content-Security-Policy") != "" {
			t.Errorf("%s carries a page CSP", name)
		}
	}

	resp, err := r.GetAsset(t.Context(), api.GetAssetRequestObject{Name: "secrets.txt"})
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := resp.(api.GetAsset404Response); !ok {
		t.Errorf("unknown asset = %T, want 404", resp)
	}
}
