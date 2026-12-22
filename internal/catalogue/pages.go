package catalogue

import (
	"context"
	"embed"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/platform/web"
)

// Permissions the catalogue's routes declare in the contract. The identity
// module's roles grant them.
const (
	PermRead   = "catalogue:read"
	PermManage = "catalogue:manage"
)

//go:embed web
var pageFiles embed.FS

// pages are the catalogue's templates, each combined with the shared layout
// (ADR 0007).
type pages struct {
	list, product, create, edit, notFound *web.Template
}

func newPages(r *web.Renderer) pages {
	parse := func(name string) *web.Template { return r.MustParse(pageFiles, "web/errors.html", "web/"+name) }

	return pages{
		list:     parse("list.html"),
		product:  parse("product.html"),
		create:   parse("new.html"),
		edit:     parse("edit.html"),
		notFound: parse("notfound.html"),
	}
}

// page is a rendered page. It implements every page operation's generated
// response interface.
type page struct{ web.Response }

func (p page) VisitGetCataloguePageResponse(w http.ResponseWriter) error        { return p.Write(w) }
func (p page) VisitGetCatalogueNewPageResponse(w http.ResponseWriter) error     { return p.Write(w) }
func (p page) VisitPostCatalogueNewPageResponse(w http.ResponseWriter) error    { return p.Write(w) }
func (p page) VisitGetCatalogueProductPageResponse(w http.ResponseWriter) error { return p.Write(w) }
func (p page) VisitGetCatalogueEditPageResponse(w http.ResponseWriter) error    { return p.Write(w) }
func (p page) VisitPostCatalogueEditPageResponse(w http.ResponseWriter) error   { return p.Write(w) }
func (p page) VisitPostCatalogueUnitPageResponse(w http.ResponseWriter) error   { return p.Write(w) }
func (p page) VisitPostCatalogueUnitRemovePageResponse(w http.ResponseWriter) error {
	return p.Write(w)
}

// seeOther is the 303 after a form is saved, so reloading the next page does
// not post the form again.
type seeOther string

func (s seeOther) write(w http.ResponseWriter) error {
	w.Header().Set("Location", string(s))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusSeeOther)

	return nil
}

func (s seeOther) VisitPostCatalogueNewPageResponse(w http.ResponseWriter) error  { return s.write(w) }
func (s seeOther) VisitPostCatalogueEditPageResponse(w http.ResponseWriter) error { return s.write(w) }
func (s seeOther) VisitPostCatalogueUnitPageResponse(w http.ResponseWriter) error { return s.write(w) }
func (s seeOther) VisitPostCatalogueUnitRemovePageResponse(w http.ResponseWriter) error {
	return s.write(w)
}

func productPath(id uuid.UUID) seeOther { return seeOther("/catalogue/" + id.String()) }

func (s *Service) render(ctx context.Context, t *web.Template, status int, title, path string, data any) (page, error) {
	r, err := t.Render(ctx, status, web.Page{Title: title, Path: path, Viewer: s.opts.Viewer(ctx), Data: data})

	return page{r}, err //nolint:wrapcheck // Render names the page
}

func (s *Service) canManage(ctx context.Context) bool { return s.opts.Viewer(ctx).Can(PermManage) }

func (s *Service) notFound(ctx context.Context) (page, error) {
	return s.render(ctx, s.pages.notFound, http.StatusNotFound, "Training product not found", "", nil)
}

type kindOption struct {
	Value    Kind
	Label    string
	Selected bool
}

func kindOptions(selected Kind) []kindOption {
	out := make([]kindOption, 0, len(Kinds()))
	for _, k := range Kinds() {
		out = append(out, kindOption{Value: k, Label: k.Label(), Selected: k == selected})
	}

	return out
}

type listData struct {
	Products        []Product
	Truncated       bool
	Query           string
	Kinds           []kindOption
	IncludeInactive bool
	CanManage       bool
	Errors          map[string]string
}

// GetCataloguePage lists and searches the catalogue.
func (s *Service) GetCataloguePage(ctx context.Context, req api.GetCataloguePageRequestObject) (api.GetCataloguePageResponseObject, error) {
	f := filterFrom(req.Params.Kind, req.Params.Q, req.Params.IncludeInactive)
	d := listData{Query: f.Query, Kinds: kindOptions(f.Kind), IncludeInactive: f.IncludeInactive, CanManage: s.canManage(ctx)}

	products, truncated, err := s.List(ctx, f)

	var verr *ValidationError

	switch {
	case errors.As(err, &verr):
		d.Errors = verr.Fields
	case err != nil:
		return nil, err
	default:
		d.Products, d.Truncated = products, truncated
	}

	return s.render(ctx, s.pages.list, http.StatusOK, "Catalogue", "/catalogue", d)
}

type createData struct {
	Code, Title string
	Kinds       []kindOption
	Errors      map[string]string
}

// GetCatalogueNewPage shows the form to add a product.
func (s *Service) GetCatalogueNewPage(ctx context.Context, _ api.GetCatalogueNewPageRequestObject) (api.GetCatalogueNewPageResponseObject, error) {
	return s.render(ctx, s.pages.create, http.StatusOK, "Add a training product", "/catalogue", createData{Kinds: kindOptions("")})
}

// PostCatalogueNewPage adds a product from the form, or shows the form again
// with the problems marked.
func (s *Service) PostCatalogueNewPage(ctx context.Context, req api.PostCatalogueNewPageRequestObject) (api.PostCatalogueNewPageResponseObject, error) {
	n := NewProduct{Code: req.Body.Code, Title: req.Body.Title, Kind: Kind(req.Body.Kind)}

	p, err := s.Create(ctx, n)
	if err == nil {
		return productPath(p.ID), nil
	}

	d := createData{Code: n.Code, Title: n.Title, Kinds: kindOptions(n.Kind)}

	var verr *ValidationError

	switch {
	case errors.As(err, &verr):
		d.Errors = verr.Fields
	case errors.Is(err, ErrCodeTaken):
		d.Errors = map[string]string{"code": "A training product with this code is already in the catalogue."}
	default:
		return nil, err
	}

	return s.render(ctx, s.pages.create, http.StatusUnprocessableEntity, "Add a training product", "/catalogue", d)
}

type productData struct {
	Detail

	CanManage bool
	UnitCode  string
	Core      bool
	Errors    map[string]string
}

// GetCatalogueProductPage shows a product and its units, and audits the
// view.
func (s *Service) GetCatalogueProductPage(ctx context.Context, req api.GetCatalogueProductPageRequestObject) (api.GetCatalogueProductPageResponseObject, error) {
	d, err := s.Get(ctx, req.Id)
	if errors.Is(err, ErrNotFound) {
		return s.notFound(ctx)
	}

	if err != nil {
		return nil, err
	}

	s.recordViewed(ctx, d.ID, "GetCatalogueProductPage")

	return s.renderProduct(ctx, http.StatusOK, productData{Detail: d, CanManage: s.canManage(ctx), Core: true})
}

func (s *Service) renderProduct(ctx context.Context, status int, d productData) (page, error) {
	return s.render(ctx, s.pages.product, status, d.Code+" "+d.Title, "/catalogue", d)
}

type editData struct {
	Product Product
	Title   string
	Active  bool
	Errors  map[string]string
}

// GetCatalogueEditPage shows the form to change a product.
func (s *Service) GetCatalogueEditPage(ctx context.Context, req api.GetCatalogueEditPageRequestObject) (api.GetCatalogueEditPageResponseObject, error) {
	d, err := s.Get(ctx, req.Id)
	if errors.Is(err, ErrNotFound) {
		return s.notFound(ctx)
	}

	if err != nil {
		return nil, err
	}

	return s.render(ctx, s.pages.edit, http.StatusOK, "Change "+d.Code, "/catalogue",
		editData{Product: d.Product, Title: d.Title, Active: d.Active})
}

// PostCatalogueEditPage saves the form, or shows it again with the problems
// marked. An unticked checkbox is not sent, so a missing active means not
// offered.
func (s *Service) PostCatalogueEditPage(ctx context.Context, req api.PostCatalogueEditPageRequestObject) (api.PostCatalogueEditPageResponseObject, error) {
	active := req.Body.Active != nil

	p, err := s.Update(ctx, req.Id, Changes{Title: &req.Body.Title, Active: &active})
	if err == nil {
		return productPath(p.ID), nil
	}

	if errors.Is(err, ErrNotFound) {
		return s.notFound(ctx)
	}

	var verr *ValidationError
	if !errors.As(err, &verr) {
		return nil, err
	}

	cur, err := s.Get(ctx, req.Id)
	if err != nil {
		return nil, err
	}

	return s.render(ctx, s.pages.edit, http.StatusUnprocessableEntity, "Change "+cur.Code, "/catalogue",
		editData{Product: cur.Product, Title: req.Body.Title, Active: active, Errors: verr.Fields})
}

// PostCatalogueUnitPage adds a unit, found by its code, to a qualification
// or skill set, or shows the product page again with the problem marked.
func (s *Service) PostCatalogueUnitPage(ctx context.Context, req api.PostCatalogueUnitPageRequestObject) (api.PostCatalogueUnitPageResponseObject, error) {
	core := req.Body.Core == nil || *req.Body.Core != "elective"
	code := NormaliseCode(req.Body.UnitCode)

	var fields map[string]string

	unit, err := s.ByCode(ctx, code)

	switch {
	case errors.Is(err, ErrNotFound):
		fields = map[string]string{"unit_code": "There is no unit with this code in the catalogue. Add it first."}
	case err != nil:
		return nil, err
	default:
		err = s.SetUnit(ctx, req.Id, unit.ID, core)

		var verr *ValidationError

		switch {
		case err == nil:
			return productPath(req.Id), nil
		case errors.Is(err, ErrNotFound):
			return s.notFound(ctx)
		case errors.As(err, &verr):
			fields = map[string]string{}

			for k, v := range verr.Fields {
				if k == "unit" {
					k = "unit_code"
				}

				fields[k] = v
			}
		default:
			return nil, err
		}
	}

	d, err := s.Get(ctx, req.Id)
	if errors.Is(err, ErrNotFound) {
		return s.notFound(ctx)
	}

	if err != nil {
		return nil, err
	}

	return s.renderProduct(ctx, http.StatusUnprocessableEntity, productData{
		Detail: d, CanManage: true, UnitCode: code, Core: core, Errors: fields,
	})
}

// PostCatalogueUnitRemovePage takes a unit out of a qualification or skill
// set.
func (s *Service) PostCatalogueUnitRemovePage(ctx context.Context, req api.PostCatalogueUnitRemovePageRequestObject) (api.PostCatalogueUnitRemovePageResponseObject, error) {
	err := s.RemoveUnit(ctx, req.Id, req.UnitId)
	if errors.Is(err, ErrNotFound) {
		return s.notFound(ctx)
	}

	if err != nil {
		return nil, err
	}

	return productPath(req.Id), nil
}
