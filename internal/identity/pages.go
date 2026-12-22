package identity

import (
	"context"
	"embed"
	"net/http"

	"github.com/nvims/sms/api"
)

//go:embed web
var web embed.FS

// pageCSP allows only this origin's own script, style and fetches: no inline
// script or style, no framing.
const pageCSP = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; " +
	"img-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// asset is a static file served with security headers.
type asset struct {
	name        string
	contentType string
	page        bool
}

var assets = map[api.GetBreakGlassAssetParamsName]asset{
	"passkey.js":  {name: "web/passkey.js", contentType: "text/javascript; charset=utf-8"},
	"passkey.css": {name: "web/passkey.css", contentType: "text/css; charset=utf-8"},
}

func (a asset) visit(w http.ResponseWriter) error {
	body, err := web.ReadFile(a.name)
	if err != nil {
		return err //nolint:wrapcheck // embedded at build time; cannot fail
	}

	h := w.Header()
	h.Set("Content-Type", a.contentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")

	if a.page {
		h.Set("Content-Security-Policy", pageCSP)
		h.Set("Cache-Control", "no-store")
	} else {
		h.Set("Cache-Control", "no-cache")
	}

	w.WriteHeader(http.StatusOK)
	_, err = w.Write(body)

	return err //nolint:wrapcheck // response already started
}

// VisitGetBreakGlassResponse implements the generated interface.
func (a asset) VisitGetBreakGlassResponse(w http.ResponseWriter) error { return a.visit(w) }

// VisitGetBreakGlassEnrolResponse implements the generated interface.
func (a asset) VisitGetBreakGlassEnrolResponse(w http.ResponseWriter) error { return a.visit(w) }

// VisitGetBreakGlassAssetResponse implements the generated interface.
func (a asset) VisitGetBreakGlassAssetResponse(w http.ResponseWriter) error { return a.visit(w) }

// GetBreakGlass serves the break-glass sign-in page.
func (s *Service) GetBreakGlass(context.Context, api.GetBreakGlassRequestObject) (api.GetBreakGlassResponseObject, error) {
	return asset{name: "web/break-glass.html", contentType: "text/html; charset=utf-8", page: true}, nil
}

// GetBreakGlassEnrol serves the passkey enrolment page.
func (s *Service) GetBreakGlassEnrol(context.Context, api.GetBreakGlassEnrolRequestObject) (api.GetBreakGlassEnrolResponseObject, error) {
	return asset{name: "web/enrol.html", contentType: "text/html; charset=utf-8", page: true}, nil
}

// GetBreakGlassAsset serves the pages' script and stylesheet.
func (s *Service) GetBreakGlassAsset(_ context.Context, req api.GetBreakGlassAssetRequestObject) (api.GetBreakGlassAssetResponseObject, error) {
	a, ok := assets[req.Name]
	if !ok {
		return api.GetBreakGlassAsset404Response{}, nil
	}

	return a, nil
}
