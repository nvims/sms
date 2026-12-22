package catalogue

import (
	"context"
	"errors"
	"fmt"

	"github.com/nvims/sms/api"
)

// The JSON operations of the generated API server.

// ListCatalogueProducts lists training products.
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

// CreateCatalogueProduct adds a training product.
func (s *Service) CreateCatalogueProduct(ctx context.Context, req api.CreateCatalogueProductRequestObject) (api.CreateCatalogueProductResponseObject, error) {
	p, err := s.Create(ctx, NewProduct{Code: req.Body.Code, Title: req.Body.Title, Kind: Kind(req.Body.Kind)})

	var verr *ValidationError

	switch {
	case errors.As(err, &verr):
		return api.CreateCatalogueProduct422JSONResponse(validationJSON(verr)), nil
	case errors.Is(err, ErrCodeTaken):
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

// GetCatalogueProduct returns a training product with its units, and
// audits the view.
func (s *Service) GetCatalogueProduct(ctx context.Context, req api.GetCatalogueProductRequestObject) (api.GetCatalogueProductResponseObject, error) {
	d, err := s.Get(ctx, req.Id)
	if errors.Is(err, ErrNotFound) {
		return api.GetCatalogueProduct404JSONResponse{Error: err.Error()}, nil
	}

	if err != nil {
		return nil, err
	}

	s.recordViewed(ctx, d.ID, "GetCatalogueProduct")

	return api.GetCatalogueProduct200JSONResponse{
		Product: productJSON(d.Product),
		Units:   membersJSON(d.Units),
		PartOf:  membersJSON(d.PartOf),
	}, nil
}

// UpdateCatalogueProduct changes a training product's title or whether it
// is offered.
func (s *Service) UpdateCatalogueProduct(ctx context.Context, req api.UpdateCatalogueProductRequestObject) (api.UpdateCatalogueProductResponseObject, error) {
	if req.Body.Title == nil && req.Body.Active == nil {
		return api.UpdateCatalogueProduct422JSONResponse(validationJSON(&ValidationError{
			Fields: map[string]string{"title": "Give a title or active to change."},
		})), nil
	}

	p, err := s.Update(ctx, req.Id, Changes{Title: req.Body.Title, Active: req.Body.Active})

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

// PutCatalogueProductUnit adds a unit to a qualification or skill set, or
// changes whether it is core.
func (s *Service) PutCatalogueProductUnit(ctx context.Context, req api.PutCatalogueProductUnitRequestObject) (api.PutCatalogueProductUnitResponseObject, error) {
	err := s.SetUnit(ctx, req.Id, req.UnitId, req.Body.Core)

	var verr *ValidationError

	switch {
	case errors.As(err, &verr):
		return api.PutCatalogueProductUnit422JSONResponse(validationJSON(verr)), nil
	case errors.Is(err, ErrNotFound):
		return api.PutCatalogueProductUnit404JSONResponse{Error: err.Error()}, nil
	case err != nil:
		return nil, err
	}

	return api.PutCatalogueProductUnit204Response{}, nil
}

// DeleteCatalogueProductUnit takes a unit out of a qualification or skill
// set.
func (s *Service) DeleteCatalogueProductUnit(ctx context.Context, req api.DeleteCatalogueProductUnitRequestObject) (api.DeleteCatalogueProductUnitResponseObject, error) {
	err := s.RemoveUnit(ctx, req.Id, req.UnitId)
	if errors.Is(err, ErrNotFound) {
		return api.DeleteCatalogueProductUnit404JSONResponse{Error: "the unit is not part of this training product"}, nil
	}

	if err != nil {
		return nil, err
	}

	return api.DeleteCatalogueProductUnit204Response{}, nil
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

func productJSON(p Product) api.CatalogueProduct {
	return api.CatalogueProduct{
		Id: p.ID, Code: p.Code, Title: p.Title, Kind: api.CatalogueKind(p.Kind), Active: p.Active,
		CreatedAt: p.CreatedAt.UTC(), UpdatedAt: p.UpdatedAt.UTC(),
	}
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
