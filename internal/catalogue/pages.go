package catalogue

import (
	"context"
	"embed"
	"errors"
	"net/http"
	"strconv"
	"strings"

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
	list, product, chooseKind, form, notFound *web.Template
}

func newPages(r *web.Renderer) pages {
	parse := func(name string) *web.Template { return r.MustParse(pageFiles, "web/errors.html", "web/"+name) }

	return pages{
		list:       parse("list.html"),
		product:    parse("product.html"),
		chooseKind: parse("choose.html"),
		form:       parse("form.html"),
		notFound:   parse("notfound.html"),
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
func (p page) VisitPostCatalogueSubjectPageResponse(w http.ResponseWriter) error {
	return p.Write(w)
}

func (p page) VisitPostCatalogueSubjectRemovePageResponse(w http.ResponseWriter) error {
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
func (s seeOther) VisitPostCatalogueSubjectPageResponse(w http.ResponseWriter) error {
	return s.write(w)
}

func (s seeOther) VisitPostCatalogueSubjectRemovePageResponse(w http.ResponseWriter) error {
	return s.write(w)
}

func productPath(id uuid.UUID) seeOther { return seeOther("/catalogue/" + id.String()) }

func (s *Service) render(ctx context.Context, t *web.Template, status int, title string, data any) (page, error) {
	r, err := t.Render(ctx, status, web.Page{Title: title, Path: "/catalogue", Viewer: s.opts.Viewer(ctx), Data: data})

	return page{r}, err //nolint:wrapcheck // Render names the page
}

func (s *Service) canManage(ctx context.Context) bool { return s.opts.Viewer(ctx).Can(PermManage) }

func (s *Service) notFound(ctx context.Context) (page, error) {
	return s.render(ctx, s.pages.notFound, http.StatusNotFound, "Training product not found", nil)
}

type kindOption struct {
	Value    Kind
	Label    string
	Hint     string
	Selected bool
}

func kindOptions(selected Kind) []kindOption {
	out := make([]kindOption, 0, len(Kinds()))
	for _, k := range Kinds() {
		out = append(out, kindOption{Value: k, Label: k.Label(), Hint: k.Hint(), Selected: k == selected})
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

	return s.render(ctx, s.pages.list, http.StatusOK, "Catalogue", d)
}

// formData is the add or edit form. Values hold the text as entered, so a
// form with problems comes back as it was typed.
type formData struct {
	New             bool
	Kind            Kind
	ID              uuid.UUID
	ReferenceNumber string
	Values          map[string]string
	Active          bool
	ProgramTypes    []Option
	Levels          []Option
	Errors          map[string]string
}

func (f formData) IsProgram() bool { return f.Kind == KindProgram }

func newForm(kind Kind) formData {
	return formData{Kind: kind, Values: map[string]string{}, ProgramTypes: ProgramTypes, Levels: LevelsOfEducation, Active: true}
}

func formFromProduct(p Product) formData {
	f := newForm(p.Kind)
	f.ID, f.ReferenceNumber, f.Active = p.ID, p.ReferenceNumber, p.Active
	f.Values = map[string]string{
		fieldName: p.Name, fieldProgramType: p.ProgramType, fieldLevel: p.LevelOfEducation,
		fieldFoE: p.FieldOfEducation, fieldOccupation: p.OccupationIdentifier,
	}

	if p.NominalHours != nil {
		f.Values[fieldHours] = strconv.Itoa(*p.NominalHours)
	}

	if p.Vocational != nil {
		f.Values[fieldVocational] = map[bool]string{true: "yes", false: "no"}[*p.Vocational]
	}

	return f
}

// parseForm reads the details from a submitted form. Problems that come
// from the form itself (hours that are not a number, a vocational answer
// other than yes or no) are returned for the form to show.
func parseForm(b api.CatalogueProductForm) (Details, map[string]string, problems) {
	get := func(s *string) string {
		if s == nil {
			return ""
		}

		return strings.TrimSpace(*s)
	}

	values := map[string]string{
		fieldName: b.Name, fieldProgramType: get(b.ProgramType), fieldLevel: get(b.LevelOfEducation),
		fieldHours: get(b.NominalHours), fieldFoE: get(b.FieldOfEducation), fieldOccupation: get(b.OccupationIdentifier),
		fieldVocational: get(b.Vocational),
	}

	d := Details{
		Name: b.Name, ProgramType: values[fieldProgramType], LevelOfEducation: values[fieldLevel],
		FieldOfEducation: values[fieldFoE], OccupationIdentifier: values[fieldOccupation], Active: b.Active != nil,
	}

	p := problems{}

	if h := values[fieldHours]; h != "" {
		n, err := strconv.Atoi(h)
		if err != nil {
			p.add(fieldHours, "Enter the nominal hours as a whole number, such as 120.")
		} else {
			d.NominalHours = &n
		}
	}

	switch values[fieldVocational] {
	case "":
	case "yes", "no":
		v := values[fieldVocational] == "yes"
		d.Vocational = &v
	default:
		p.add(fieldVocational, "Choose yes or no.")
	}

	return d, values, p
}

// merge adds the service's problems to the form's own.
func merge(p problems, err error) (map[string]string, error) {
	var verr *ValidationError

	switch {
	case err == nil:
	case errors.As(err, &verr):
		for k, v := range verr.Fields {
			p.add(k, v)
		}
	default:
		return nil, err
	}

	return p, nil
}

// GetCatalogueNewPage asks whether to add a program or a subject, then shows
// the form for that kind.
func (s *Service) GetCatalogueNewPage(ctx context.Context, req api.GetCatalogueNewPageRequestObject) (api.GetCatalogueNewPageResponseObject, error) {
	if req.Params.Kind == nil || !Kind(*req.Params.Kind).Valid() {
		return s.render(ctx, s.pages.chooseKind, http.StatusOK, "Add to the catalogue", kindOptions(""))
	}

	f := newForm(Kind(*req.Params.Kind))
	f.New = true

	return s.render(ctx, s.pages.form, http.StatusOK, "Add a "+strings.ToLower(f.Kind.Label()), f)
}

// PostCatalogueNewPage adds a product from the form, or shows the form again
// with the problems marked.
func (s *Service) PostCatalogueNewPage(ctx context.Context, req api.PostCatalogueNewPageRequestObject) (api.PostCatalogueNewPageResponseObject, error) {
	kind := Kind(strings.TrimSpace(deref(req.Body.Kind)))
	if !kind.Valid() {
		return s.render(ctx, s.pages.chooseKind, http.StatusUnprocessableEntity, "Add to the catalogue", kindOptions(""))
	}

	d, values, formProblems := parseForm(*req.Body)
	ref := NormaliseReferenceNumber(deref(req.Body.ReferenceNumber))

	var err error

	if len(formProblems) == 0 {
		var p Product

		p, err = s.Create(ctx, NewProduct{Kind: kind, ReferenceNumber: ref, Details: d})
		if err == nil {
			return productPath(p.ID), nil
		}

		if errors.Is(err, ErrReferenceNumTaken) {
			err = &ValidationError{Fields: map[string]string{fieldReference: "A program or subject with this reference number is already in the catalogue."}}
		}
	}

	fields, err := merge(formProblems, err)
	if err != nil {
		return nil, err
	}

	f := newForm(kind)
	f.New, f.ReferenceNumber, f.Values, f.Errors = true, ref, values, fields

	return s.render(ctx, s.pages.form, http.StatusUnprocessableEntity, "Add a "+strings.ToLower(kind.Label()), f)
}

type productData struct {
	Detail

	CanManage      bool
	SubjectRef     string
	Core           bool
	Errors         map[string]string
	Warnings       []Check
	NeededUnlessOn []Check
}

// GetCatalogueProductPage shows a product, its checks and its subjects or
// programs, and audits the view.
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
	for _, c := range d.Checks {
		if c.Severity == SeverityWarning {
			d.Warnings = append(d.Warnings, c)
		} else {
			d.NeededUnlessOn = append(d.NeededUnlessOn, c)
		}
	}

	return s.render(ctx, s.pages.product, status, d.ReferenceNumber+" "+d.Name, d)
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

	return s.render(ctx, s.pages.form, http.StatusOK, "Change "+d.ReferenceNumber, formFromProduct(d.Product))
}

// PostCatalogueEditPage saves the form, or shows it again with the problems
// marked. Blank fields are cleared. An unticked checkbox is not sent, so a
// missing active means no longer offered.
func (s *Service) PostCatalogueEditPage(ctx context.Context, req api.PostCatalogueEditPageRequestObject) (api.PostCatalogueEditPageResponseObject, error) {
	cur, err := s.Get(ctx, req.Id)
	if errors.Is(err, ErrNotFound) {
		return s.notFound(ctx)
	}

	if err != nil {
		return nil, err
	}

	d, values, formProblems := parseForm(*req.Body)

	if len(formProblems) == 0 {
		_, err = s.Update(ctx, req.Id, d)
		if err == nil {
			return productPath(req.Id), nil
		}

		if errors.Is(err, ErrNotFound) {
			return s.notFound(ctx)
		}
	}

	fields, err := merge(formProblems, err)
	if err != nil {
		return nil, err
	}

	f := formFromProduct(cur.Product)
	f.Values, f.Active, f.Errors = values, d.Active, fields

	return s.render(ctx, s.pages.form, http.StatusUnprocessableEntity, "Change "+cur.ReferenceNumber, f)
}

// PostCatalogueSubjectPage adds a subject, found by its reference number, to
// a program, or shows the program's page again with the problem marked.
func (s *Service) PostCatalogueSubjectPage(ctx context.Context, req api.PostCatalogueSubjectPageRequestObject) (api.PostCatalogueSubjectPageResponseObject, error) {
	core := req.Body.Core == nil || *req.Body.Core != "elective"
	ref := NormaliseReferenceNumber(req.Body.SubjectReferenceNumber)

	var fields map[string]string

	subj, err := s.ByReferenceNumber(ctx, ref)

	switch {
	case errors.Is(err, ErrNotFound):
		fields = map[string]string{fieldSubjectRef: "There is no subject with this reference number in the catalogue. Add it first."}
	case err != nil:
		return nil, err
	default:
		err = s.SetSubject(ctx, req.Id, subj.ID, core)

		var verr *ValidationError

		switch {
		case err == nil:
			return productPath(req.Id), nil
		case errors.Is(err, ErrNotFound):
			return s.notFound(ctx)
		case errors.As(err, &verr):
			fields = map[string]string{}

			for k, v := range verr.Fields {
				if k == fieldSubject {
					k = fieldSubjectRef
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
		Detail: d, CanManage: true, SubjectRef: ref, Core: core, Errors: fields,
	})
}

// PostCatalogueSubjectRemovePage takes a subject out of a program.
func (s *Service) PostCatalogueSubjectRemovePage(ctx context.Context, req api.PostCatalogueSubjectRemovePageRequestObject) (api.PostCatalogueSubjectRemovePageResponseObject, error) {
	err := s.RemoveSubject(ctx, req.Id, req.SubjectId)
	if errors.Is(err, ErrNotFound) {
		return s.notFound(ctx)
	}

	if err != nil {
		return nil, err
	}

	return productPath(req.Id), nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}
