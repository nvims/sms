package students

import (
	"context"
	"errors"
	"fmt"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/nvims/sms/api"
)

// The JSON operations of the generated API server.

// ListStudents lists or searches students, and audits the list.
func (s *Service) ListStudents(ctx context.Context, req api.ListStudentsRequestObject) (api.ListStudentsResponseObject, error) {
	students, truncated, err := s.List(ctx, Filter{Query: deref(req.Params.Q)})

	var verr *ValidationError
	if errors.As(err, &verr) {
		return api.ListStudents422JSONResponse(validationJSON(verr)), nil
	}

	if err != nil {
		return nil, err
	}

	s.recordListed(ctx, "ListStudents")

	out := api.StudentList{Students: make([]api.Student, len(students)), Truncated: truncated}
	for i, st := range students {
		out.Students[i] = studentJSON(st)
	}

	return api.ListStudents200JSONResponse(out), nil
}

// CreateStudent adds a student.
func (s *Service) CreateStudent(ctx context.Context, req api.CreateStudentRequestObject) (api.CreateStudentResponseObject, error) {
	st, err := s.Create(ctx, detailsFrom(*req.Body))

	var verr *ValidationError

	switch {
	case errors.As(err, &verr):
		return api.CreateStudent422JSONResponse(validationJSON(verr)), nil
	case errors.Is(err, ErrIdentifierTaken), errors.Is(err, ErrUSITaken):
		return api.CreateStudent409JSONResponse{Error: err.Error()}, nil
	case err != nil:
		return nil, err
	}

	location := "/api/students/" + st.ID.String()

	return api.CreateStudent201JSONResponse{
		Body:    studentJSON(st),
		Headers: api.CreateStudent201ResponseHeaders{Location: &location},
	}, nil
}

// GetStudent returns a student with the checks on their data, and audits
// the view.
func (s *Service) GetStudent(ctx context.Context, req api.GetStudentRequestObject) (api.GetStudentResponseObject, error) {
	d, err := s.Get(ctx, req.Id)
	if errors.Is(err, ErrNotFound) {
		return api.GetStudent404JSONResponse{Error: err.Error()}, nil
	}

	if err != nil {
		return nil, err
	}

	s.recordViewed(ctx, d.ID, "GetStudent")

	checks := make([]api.StudentCheck, len(d.Checks))
	for i, c := range d.Checks {
		refs := make([]api.StudentRef, len(c.Students))
		for j, r := range c.Students {
			refs[j] = api.StudentRef{Id: r.ID, StudentIdentifier: r.StudentIdentifier}
		}

		checks[i] = api.StudentCheck{
			Rule: c.Rule, Severity: api.StudentCheckSeverity(c.Severity), Field: c.Field, Message: c.Message, Students: refs,
		}
	}

	return api.GetStudent200JSONResponse{Student: studentJSON(d.Student), Checks: checks}, nil
}

// UpdateStudent replaces a student's details.
func (s *Service) UpdateStudent(ctx context.Context, req api.UpdateStudentRequestObject) (api.UpdateStudentResponseObject, error) {
	st, err := s.Update(ctx, req.Id, detailsFrom(*req.Body))

	var verr *ValidationError

	switch {
	case errors.As(err, &verr):
		return api.UpdateStudent422JSONResponse(validationJSON(verr)), nil
	case errors.Is(err, ErrNotFound):
		return api.UpdateStudent404JSONResponse{Error: err.Error()}, nil
	case errors.Is(err, ErrIdentifierTaken), errors.Is(err, ErrUSITaken):
		return api.UpdateStudent409JSONResponse{Error: err.Error()}, nil
	case err != nil:
		return nil, err
	}

	return api.UpdateStudent200JSONResponse(studentJSON(st)), nil
}

func detailsFrom(d api.StudentDetails) Details {
	out := Details{
		StudentIdentifier: deref(d.StudentIdentifier), PersonTitle: deref(d.PersonTitle),
		FirstGivenName: deref(d.FirstGivenName), OtherGivenName: deref(d.OtherGivenName), FamilyName: deref(d.FamilyName),
		USI: deref(d.Usi), USIExempt: d.UsiExempt,
		EmailPrimary: deref(d.EmailPrimary), EmailSecondary: deref(d.EmailSecondary),
		HomePhone: deref(d.HomePhone), MobilePhone: deref(d.MobilePhone), WorkPhone: deref(d.WorkPhone),
	}

	if d.DateOfBirth != nil {
		t := d.DateOfBirth.Time
		out.DateOfBirth = &t
	}

	if d.DateOfBirthAccuracy != nil {
		out.DateOfBirthAccuracy = string(*d.DateOfBirthAccuracy)
	}

	if d.Gender != nil {
		out.Gender = string(*d.Gender)
	}

	return out
}

func studentJSON(st Student) api.Student {
	d := api.StudentDetails{
		StudentIdentifier: optional(st.StudentIdentifier), PersonTitle: optional(st.PersonTitle),
		FirstGivenName: optional(st.FirstGivenName), OtherGivenName: optional(st.OtherGivenName),
		FamilyName: optional(st.FamilyName), Usi: optional(st.USI), UsiExempt: st.USIExempt,
		EmailPrimary: optional(st.EmailPrimary), EmailSecondary: optional(st.EmailSecondary),
		HomePhone: optional(st.HomePhone), MobilePhone: optional(st.MobilePhone), WorkPhone: optional(st.WorkPhone),
	}

	if st.DateOfBirth != nil {
		d.DateOfBirth = &openapi_types.Date{Time: *st.DateOfBirth}
	}

	if st.DateOfBirthAccuracy != "" {
		a := api.StudentDateOfBirthAccuracy(st.DateOfBirthAccuracy)
		d.DateOfBirthAccuracy = &a
	}

	if st.Gender != "" {
		g := api.StudentGender(st.Gender)
		d.Gender = &g
	}

	return api.Student{Id: st.ID, Details: d, CreatedAt: st.CreatedAt.UTC(), UpdatedAt: st.UpdatedAt.UTC()}
}

func optional(s string) *string {
	if s == "" {
		return nil
	}

	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

func validationJSON(e *ValidationError) api.ValidationError {
	return api.ValidationError{Error: fmt.Sprintf("%d field(s) are invalid", len(e.Fields)), Fields: e.Fields}
}
