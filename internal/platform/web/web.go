// Package web renders the server-side HTML pages: one shared layout (header,
// navigation, theme toggle, footer), its stylesheet and script, and the
// security headers every page carries.
//
// Modules keep their own page templates. Each defines a "main" template,
// which Renderer.Parse combines with the layout. A module renders a page
// with Template.Render and returns the result from its generated handler.
//
// Navigation only hides links a viewer cannot use. It is never access
// control: every route still declares and enforces its own permission.
package web

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"strings"

	"github.com/nvims/sms/api"
)

//go:embed templates static
var files embed.FS

// ContentSecurityPolicy allows only this origin's own script, style and
// fetches: no inline script or style, no plugins, no framing.
const ContentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; " +
	"img-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// NavItem is one link in the main navigation.
type NavItem struct {
	Label string
	Href  string
	// Permission is what a viewer needs to see the link: api.PermissionPublic,
	// api.PermissionSignedIn or a permission a role grants. Use the same one
	// the linked page's route declares.
	Permission string
}

// Options configure the Renderer.
type Options struct {
	// SignInURL is linked from the header when nobody is signed in. Empty
	// means sign-in is not configured, and no link is shown.
	SignInURL string
	// SignOutURL is where the header's sign-out button posts.
	SignOutURL string
	// Nav is the main navigation, in order.
	Nav []NavItem
}

// Viewer is the person looking at a page. A nil *Viewer is someone who is
// not signed in.
type Viewer struct {
	// Name is shown in the header. It is for display only.
	Name string
	has  func(permission string) bool
}

// NewViewer returns a signed-in viewer. has reports whether they hold a
// permission; it decides which navigation links they see.
func NewViewer(name string, has func(permission string) bool) *Viewer {
	return &Viewer{Name: name, has: has}
}

// Can reports whether the viewer may see something that needs permission.
// A nil viewer (signed out) can see only public things. Like navigation, it
// decides what a page shows, never what a route allows.
func (v *Viewer) Can(permission string) bool {
	switch permission {
	case api.PermissionPublic:
		return true
	case api.PermissionSignedIn:
		return v != nil
	default:
		return v != nil && v.has != nil && v.has(permission)
	}
}

// Renderer holds the parsed layout and the site-wide options.
type Renderer struct {
	opts   Options
	layout *template.Template
}

// New parses the layout. Every navigation item must name a permission.
func New(opts Options) (*Renderer, error) {
	var errs []error

	for _, n := range opts.Nav {
		if n.Label == "" || !strings.HasPrefix(n.Href, "/") || strings.TrimSpace(n.Permission) == "" {
			errs = append(errs, fmt.Errorf("navigation item %q (%q) needs a label, a local link and a permission", n.Label, n.Href))
		}
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	layout, err := template.New("layout.html").ParseFS(files, "templates/layout.html")
	if err != nil {
		return nil, fmt.Errorf("parse layout: %w", err)
	}

	return &Renderer{opts: opts, layout: layout}, nil
}

// MustNew is New for options known to be valid; it panics otherwise.
func MustNew(opts Options) *Renderer {
	r, err := New(opts)
	if err != nil {
		panic(err)
	}

	return r
}

// Template is the layout combined with one module page.
type Template struct {
	r *Renderer
	t *template.Template
}

// Parse combines the layout with the page templates matched by patterns in
// fsys. One of them must define "main", the page's content.
func (r *Renderer) Parse(fsys fs.FS, patterns ...string) (*Template, error) {
	t, err := r.layout.Clone()
	if err != nil {
		return nil, fmt.Errorf("clone layout: %w", err)
	}

	if _, err := t.ParseFS(fsys, patterns...); err != nil {
		return nil, fmt.Errorf("parse page: %w", err)
	}

	if t.Lookup("main") == nil {
		return nil, fmt.Errorf("page %v defines no \"main\" template", patterns)
	}

	return &Template{r: r, t: t}, nil
}

// MustParse is Parse for embedded templates; it panics on error.
func (r *Renderer) MustParse(fsys fs.FS, patterns ...string) *Template {
	t, err := r.Parse(fsys, patterns...)
	if err != nil {
		panic(err)
	}

	return t
}

// Page describes one page for the layout.
type Page struct {
	// Title is the page's own title; the layout adds the product name.
	Title string
	// Path is the page's path, used to mark the current navigation link.
	Path string
	// Viewer is who is looking: nil when nobody is signed in.
	Viewer *Viewer
	// Scripts are extra scripts the page needs, as local URLs. They are
	// loaded with defer.
	Scripts []string
	// Data is what the page's "main" template renders.
	Data any
}

type navLink struct {
	Label   string
	Href    string
	Current bool
}

type view struct {
	Page

	Nav        []navLink
	SignInURL  string
	SignOutURL string
}

// Render renders a page into a complete response. Nothing is written until
// rendering has succeeded, so a template error never leaves half a page.
func (t *Template) Render(_ context.Context, status int, p Page) (Response, error) {
	v := view{Page: p, SignInURL: t.r.opts.SignInURL, SignOutURL: t.r.opts.SignOutURL}

	for _, n := range t.r.opts.Nav {
		if p.Viewer.Can(n.Permission) {
			v.Nav = append(v.Nav, navLink{Label: n.Label, Href: n.Href, Current: n.Href == p.Path})
		}
	}

	var buf bytes.Buffer
	if err := t.t.ExecuteTemplate(&buf, "layout.html", v); err != nil {
		return Response{}, fmt.Errorf("render %q: %w", p.Title, err)
	}

	return Response{status: status, contentType: "text/html; charset=utf-8", body: buf.Bytes(), page: true}, nil
}

// Response is a rendered page or a static asset, ready to write. Modules
// wrap it to implement their generated Visit…Response interfaces.
type Response struct {
	status      int
	contentType string
	body        []byte
	page        bool
}

// Asset returns a static file response with the given content type. It is
// for modules that serve their own page scripts.
func Asset(body []byte, contentType string) Response {
	return Response{status: http.StatusOK, contentType: contentType, body: body}
}

// Write sends the response with its security headers. Pages are never
// cached, because they can show personal details. Assets are revalidated.
func (r Response) Write(w http.ResponseWriter) error {
	h := w.Header()
	h.Set("Content-Type", r.contentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")

	if r.page {
		h.Set("Content-Security-Policy", ContentSecurityPolicy)
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
	} else {
		h.Set("Cache-Control", "no-cache")
	}

	w.WriteHeader(r.status)
	_, err := w.Write(r.body)

	return err //nolint:wrapcheck // the response has already started
}

// Body returns the rendered bytes, for tests.
func (r Response) Body() []byte { return r.body }

// assets are the shared stylesheet and script, served at /assets/{name}.
var assets = map[api.GetAssetParamsName]string{
	api.AppCss: "text/css; charset=utf-8",
	api.AppJs:  "text/javascript; charset=utf-8",
}

type assetResponse struct{ Response }

// VisitGetAssetResponse implements api.GetAssetResponseObject.
func (a assetResponse) VisitGetAssetResponse(w http.ResponseWriter) error { return a.Write(w) }

// GetAsset serves the shared stylesheet and script.
func (r *Renderer) GetAsset(_ context.Context, req api.GetAssetRequestObject) (api.GetAssetResponseObject, error) {
	contentType, ok := assets[req.Name]
	if !ok {
		return api.GetAsset404Response{}, nil
	}

	body, err := files.ReadFile("static/" + string(req.Name))
	if err != nil {
		return nil, fmt.Errorf("read asset: %w", err)
	}

	return assetResponse{Asset(body, contentType)}, nil
}
