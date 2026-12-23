package catalogue

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/nvims/sms/api"
)

// The JSON operations of the generated API server.

// ListCatalogueProducts lists programs and subjects.
func (s *Service) ListCatalogueProducts(ctx context.Context, req api.ListCatalogueProductsRequestObject) (api.ListCatalogueProductsResponseObject, error) {
	products, truncated, err := s.List(ctx, filterFrom(req.Params.Kind, req.Params.Q, req.Params.IncludeInactive))

	var verr *ValidationError
	if errors.As(err, &verr) {
		return api.ListCatalogueProducts422JSONResponse(validationJSON(verr)), nil
	}

	if err != nil {
		return nil, err
	}

	out := api.CatalogueProductList{Products: make([]api.CatalogueProduct, len(products)), Truncated: truncated}
	for i, p := range products {
		out.Products[i] = productJSON(p)
	}

	return api.ListCatalogueProducts200JSONResponse(out), nil
}

// CreateCatalogueProduct adds a program or subject.
func (s *Service) CreateCatalogueProduct(ctx context.Context, req api.CreateCatalogueProductRequestObject) (api.CreateCatalogueProductResponseObject, error) {
	p, err := s.Create(ctx, NewProduct{
		Kind: Kind(req.Body.Kind), ReferenceNumber: req.Body.ReferenceNumber, Details: detailsFrom(req.Body.Details),
	})

	var verr *ValidationError

	switch {
	case errors.As(err, &verr):
		return api.CreateCatalogueProduct422JSONResponse(validationJSON(verr)), nil
	case errors.Is(err, ErrReferenceNumTaken):
		return api.CreateCatalogueProduct409JSONResponse{Error: err.Error()}, nil
	case err != nil:
		return nil, err
	}

	location := "/api/catalogue/products/" + p.ID.String()

	return api.CreateCatalogueProduct201JSONResponse{
		Body:    productJSON(p),
		Headers: api.CreateCatalogueProduct201ResponseHeaders{Location: &location},
	}, nil
}

// GetCatalogueProduct returns a program or subject with its subjects or
// programs and its checks, and audits the view.
func (s *Service) GetCatalogueProduct(ctx context.Context, req api.GetCatalogueProductRequestObject) (api.GetCatalogueProductResponseObject, error) {
	d, err := s.Get(ctx, req.Id)
	if errors.Is(err, ErrNotFound) {
		return api.GetCatalogueProduct404JSONResponse{Error: err.Error()}, nil
	}

	if err != nil {
		return nil, err
	}

	s.recordViewed(ctx, d.ID, "GetCatalogueProduct")

	checks := make([]api.CatalogueCheck, len(d.Checks))
	for i, c := range d.Checks {
		checks[i] = api.CatalogueCheck{Rule: c.Rule, Severity: api.CatalogueCheckSeverity(c.Severity), Field: c.Field, Message: c.Message}
	}

	parents := d.ParentOfferingIDs
	if parents == nil {
		parents = []uuid.UUID{}
	}

	return api.GetCatalogueProduct200JSONResponse{
		Product:           productJSON(d.Product),
		OfferingId:        d.OfferingID,
		ParentOfferingIds: parents,
		Subjects:          membersJSON(d.Subjects),
		PartOf:            membersJSON(d.PartOf),
		Checks:            checks,
	}, nil
}

// UpdateCatalogueProduct replaces a program's or subject's details.
func (s *Service) UpdateCatalogueProduct(ctx context.Context, req api.UpdateCatalogueProductRequestObject) (api.UpdateCatalogueProductResponseObject, error) {
	p, err := s.Update(ctx, req.Id, detailsFrom(*req.Body))

	var verr *ValidationError

	switch {
	case errors.As(err, &verr):
		return api.UpdateCatalogueProduct422JSONResponse(validationJSON(verr)), nil
	case errors.Is(err, ErrNotFound):
		return api.UpdateCatalogueProduct404JSONResponse{Error: err.Error()}, nil
	case err != nil:
		return nil, err
	}

	return api.UpdateCatalogueProduct200JSONResponse(productJSON(p)), nil
}

// PutCatalogueProgramSubject adds a subject to a program, or changes
// whether it is core.
func (s *Service) PutCatalogueProgramSubject(ctx context.Context, req api.PutCatalogueProgramSubjectRequestObject) (api.PutCatalogueProgramSubjectResponseObject, error) {
	err := s.SetSubject(ctx, req.Id, req.SubjectId, req.Body.Core)

	var verr *ValidationError

	switch {
	case errors.As(err, &verr):
		return api.PutCatalogueProgramSubject422JSONResponse(validationJSON(verr)), nil
	case errors.Is(err, ErrNotFound):
		return api.PutCatalogueProgramSubject404JSONResponse{Error: err.Error()}, nil
	case err != nil:
		return nil, err
	}

	return api.PutCatalogueProgramSubject204Response{}, nil
}

// DeleteCatalogueProgramSubject takes a subject out of a program.
func (s *Service) DeleteCatalogueProgramSubject(ctx context.Context, req api.DeleteCatalogueProgramSubjectRequestObject) (api.DeleteCatalogueProgramSubjectResponseObject, error) {
	err := s.RemoveSubject(ctx, req.Id, req.SubjectId)
	if errors.Is(err, ErrNotFound) {
		return api.DeleteCatalogueProgramSubject404JSONResponse{Error: "the subject is not part of this program"}, nil
	}

	if err != nil {
		return nil, err
	}

	return api.DeleteCatalogueProgramSubject204Response{}, nil
}

func filterFrom(kind *api.CatalogueKind, q *string, includeInactive *bool) Filter {
	var f Filter

	if kind != nil {
		f.Kind = Kind(*kind)
	}

	if q != nil {
		f.Query = *q
	}

	if includeInactive != nil {
		f.IncludeInactive = *includeInactive
	}

	return f
}

func detailsFrom(d api.CatalogueProductDetails) Details {
	out := Details{Name: d.Name, NominalHours: d.NominalHours, Vocational: d.Vocational, Active: d.Active}

	if d.ProgramType != nil {
		out.ProgramType = string(*d.ProgramType)
	}

	if d.LevelOfEducation != nil {
		out.LevelOfEducation = string(*d.LevelOfEducation)
	}

	if d.FieldOfEducation != nil {
		out.FieldOfEducation = *d.FieldOfEducation
	}

	if d.OccupationIdentifier != nil {
		out.OccupationIdentifier = *d.OccupationIdentifier
	}

	return out
}

func productJSON(p Product) api.CatalogueProduct {
	d := api.CatalogueProductDetails{
		Name: p.Name, NominalHours: p.NominalHours, Vocational: p.Vocational, Active: p.Active,
		FieldOfEducation: optional(p.FieldOfEducation), OccupationIdentifier: optional(p.OccupationIdentifier),
	}

	if p.ProgramType != "" {
		t := api.CatalogueProgramType(p.ProgramType)
		d.ProgramType = &t
	}

	if p.LevelOfEducation != "" {
		l := api.CatalogueLevelOfEducation(p.LevelOfEducation)
		d.LevelOfEducation = &l
	}

	return api.CatalogueProduct{
		Id: p.ID, Kind: api.CatalogueKind(p.Kind), ReferenceNumber: p.ReferenceNumber, Details: d,
		CreatedAt: p.CreatedAt.UTC(), UpdatedAt: p.UpdatedAt.UTC(),
	}
}

func optional(s string) *string {
	if s == "" {
		return nil
	}

	return &s
}

func membersJSON(ms []Member) []api.CatalogueMember {
	out := make([]api.CatalogueMember, len(ms))
	for i, m := range ms {
		out[i] = api.CatalogueMember{Product: productJSON(m.Product), Core: m.Core}
	}

	return out
}

func validationJSON(e *ValidationError) api.ValidationError {
	return api.ValidationError{Error: fmt.Sprintf("%d field(s) are invalid", len(e.Fields)), Fields: e.Fields}
}
