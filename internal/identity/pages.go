package identity

import (
	"context"
	"embed"
	"net/http"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/platform/web"
)

//go:embed web
var pageFiles embed.FS

// pages are the identity module's templates, each combined with the shared
// layout (ADR 0007).
type pages struct {
	home, breakGlass, enrol *web.Template
}

func newPages(r *web.Renderer) pages {
	return pages{
		home:       r.MustParse(pageFiles, "web/home.html"),
		breakGlass: r.MustParse(pageFiles, "web/break-glass.html"),
		enrol:      r.MustParse(pageFiles, "web/enrol.html"),
	}
}

// Viewer describes the signed-in user, if any, for the page layout. Other
// modules' pages use it too.
func Viewer(ctx context.Context) *web.Viewer {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return nil
	}

	name := p.DisplayName
	if name == "" {
		name = p.Email
	}

	if name == "" {
		name = "Signed in"
	}

	return web.NewViewer(name, p.Has)
}

// page is a rendered HTML page.
type page struct{ web.Response }

// VisitGetHomeResponse implements the generated interface.
func (p page) VisitGetHomeResponse(w http.ResponseWriter) error { return p.Write(w) }

// VisitGetBreakGlassResponse implements the generated interface.
func (p page) VisitGetBreakGlassResponse(w http.ResponseWriter) error { return p.Write(w) }

// VisitGetBreakGlassEnrolResponse implements the generated interface.
func (p page) VisitGetBreakGlassEnrolResponse(w http.ResponseWriter) error { return p.Write(w) }

// VisitGetBreakGlassAssetResponse implements the generated interface.
func (p page) VisitGetBreakGlassAssetResponse(w http.ResponseWriter) error { return p.Write(w) }

func (s *Service) render(ctx context.Context, t *web.Template, p web.Page) (page, error) {
	p.Viewer = Viewer(ctx)

	r, err := t.Render(ctx, http.StatusOK, p)

	return page{r}, err //nolint:wrapcheck // Render names the page
}

type homeData struct {
	Name       string
	SignedIn   bool
	Roles      []string
	SignIn     bool
	BreakGlass bool
}

// GetHome serves the home page: sign-in when signed out, a greeting and the
// user's roles when signed in.
func (s *Service) GetHome(ctx context.Context, _ api.GetHomeRequestObject) (api.GetHomeResponseObject, error) {
	d := homeData{SignIn: s.opts.OIDC != nil, BreakGlass: s.passkeyErr == nil}

	if p, ok := PrincipalFrom(ctx); ok {
		d.SignedIn = true
		d.Name = Viewer(ctx).Name
		d.Roles = p.Roles
	}

	return s.render(ctx, s.pages.home, web.Page{Title: "Home", Path: "/", Data: d})
}

// GetBreakGlass serves the break-glass sign-in page.
func (s *Service) GetBreakGlass(ctx context.Context, _ api.GetBreakGlassRequestObject) (api.GetBreakGlassResponseObject, error) {
	return s.render(ctx, s.pages.breakGlass, web.Page{
		Title: "Break-glass sign-in", Path: "/break-glass", Scripts: []string{passkeyScript},
	})
}

// GetBreakGlassEnrol serves the passkey enrolment page.
func (s *Service) GetBreakGlassEnrol(ctx context.Context, _ api.GetBreakGlassEnrolRequestObject) (api.GetBreakGlassEnrolResponseObject, error) {
	return s.render(ctx, s.pages.enrol, web.Page{
		Title: "Enrol a break-glass passkey", Path: "/break-glass/enrol", Scripts: []string{passkeyScript},
	})
}

const passkeyScript = "/break-glass/assets/passkey.js"

// GetBreakGlassAsset serves the break-glass pages' passkey script.
func (s *Service) GetBreakGlassAsset(_ context.Context, req api.GetBreakGlassAssetRequestObject) (api.GetBreakGlassAssetResponseObject, error) {
	if req.Name != api.PasskeyJs {
		return api.GetBreakGlassAsset404Response{}, nil
	}

	body, err := pageFiles.ReadFile("web/passkey.js")
	if err != nil {
		return nil, err //nolint:wrapcheck // embedded at build time; cannot fail
	}

	return page{web.Asset(body, "text/javascript; charset=utf-8")}, nil
}
