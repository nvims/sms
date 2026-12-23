package students

import (
	"context"
	"embed"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/platform/web"
)

// Permissions the students module's routes declare in the contract. The
// identity module's roles grant them.
const (
	PermRead   = "students:read"
	PermManage = "students:manage"
)

// dateLayout is how dates are entered in forms (an HTML date input).
const dateLayout = time.DateOnly

//go:embed web
var pageFiles embed.FS

// pages are the module's templates, each combined with the shared layout
// (ADR 0007).
type pages struct {
	list, student, form, notFound *web.Template
}

func newPages(r *web.Renderer) pages {
	parse := func(name string) *web.Template { return r.MustParse(pageFiles, "web/errors.html", "web/"+name) }

	return pages{
		list:     parse("list.html"),
		student:  parse("student.html"),
		form:     parse("form.html"),
		notFound: parse("notfound.html"),
	}
}

// page is a rendered page. It implements every page operation's generated
// response interface.
type page struct{ web.Response }

func (p page) VisitGetStudentsPageResponse(w http.ResponseWriter) error     { return p.Write(w) }
func (p page) VisitGetStudentNewPageResponse(w http.ResponseWriter) error   { return p.Write(w) }
func (p page) VisitPostStudentNewPageResponse(w http.ResponseWriter) error  { return p.Write(w) }
func (p page) VisitGetStudentPageResponse(w http.ResponseWriter) error      { return p.Write(w) }
func (p page) VisitGetStudentEditPageResponse(w http.ResponseWriter) error  { return p.Write(w) }
func (p page) VisitPostStudentEditPageResponse(w http.ResponseWriter) error { return p.Write(w) }

// seeOther is the 303 after a form is saved, so reloading the next page does
// not post the form again.
type seeOther string

func (s seeOther) write(w http.ResponseWriter) error {
	w.Header().Set("Location", string(s))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusSeeOther)

	return nil
}

func (s seeOther) VisitPostStudentNewPageResponse(w http.ResponseWriter) error  { return s.write(w) }
func (s seeOther) VisitPostStudentEditPageResponse(w http.ResponseWriter) error { return s.write(w) }

func studentPath(id uuid.UUID) seeOther { return seeOther("/students/" + id.String()) }

func (s *Service) render(ctx context.Context, t *web.Template, status int, title string, data any) (page, error) {
	r, err := t.Render(ctx, status, web.Page{Title: title, Path: "/students", Viewer: s.opts.Viewer(ctx), Data: data})

	return page{r}, err //nolint:wrapcheck // Render names the page
}

func (s *Service) canManage(ctx context.Context) bool { return s.opts.Viewer(ctx).Can(PermManage) }

func (s *Service) notFound(ctx context.Context) (page, error) {
	return s.render(ctx, s.pages.notFound, http.StatusNotFound, "Student not found", nil)
}

type listData struct {
	Students  []Student
	Truncated bool
	Query     string
	CanManage bool
	Errors    map[string]string
}

// GetStudentsPage lists and searches students, and audits the list.
func (s *Service) GetStudentsPage(ctx context.Context, req api.GetStudentsPageRequestObject) (api.GetStudentsPageResponseObject, error) {
	d := listData{Query: normaliseText(deref(req.Params.Q)), CanManage: s.canManage(ctx)}

	students, truncated, err := s.List(ctx, Filter{Query: d.Query})

	var verr *ValidationError

	switch {
	case errors.As(err, &verr):
		d.Errors = verr.Fields
	case err != nil:
		return nil, err
	default:
		d.Students, d.Truncated = students, truncated
		s.recordListed(ctx, "GetStudentsPage")
	}

	return s.render(ctx, s.pages.list, http.StatusOK, "Students", d)
}

// formData is the add or edit form. Values hold the text as entered, so a
// form with problems comes back as it was typed.
type formData struct {
	New        bool
	ID         uuid.UUID
	Values     map[string]string
	USIExempt  bool
	Genders    []Option
	Accuracies []Option
	Errors     map[string]string
}

func newForm() formData {
	return formData{Values: map[string]string{fieldDateAccuracy: AccuracyDay}, Genders: Genders, Accuracies: DateAccuracies}
}

func formFromStudent(st Student) formData {
	f := newForm()
	f.ID, f.USIExempt = st.ID, st.USIExempt
	f.Values = map[string]string{
		fieldIdentifier: st.StudentIdentifier, fieldTitle: st.PersonTitle, fieldFirstName: st.FirstGivenName,
		fieldOtherName: st.OtherGivenName, fieldFamilyName: st.FamilyName, fieldDateAccuracy: st.DateOfBirthAccuracy,
		fieldGender: st.Gender, fieldUSI: st.USI, fieldEmailPrimary: st.EmailPrimary, fieldEmailSecondary: st.EmailSecondary,
		fieldHomePhone: st.HomePhone, fieldMobilePhone: st.MobilePhone, fieldWorkPhone: st.WorkPhone,
	}

	if st.DateOfBirth != nil {
		f.Values[fieldDateOfBirth] = st.DateOfBirth.Format(dateLayout)
	}

	if f.Values[fieldDateAccuracy] == "" {
		f.Values[fieldDateAccuracy] = AccuracyDay
	}

	return f
}

// parseForm reads the details from a submitted form. A date that is not a
// date is returned as a problem for the form to show. The accuracy is
// ignored when no date is entered, because the form always sends one.
func parseForm(b api.StudentForm) (Details, map[string]string, problems) {
	values := map[string]string{
		fieldIdentifier: deref(b.StudentIdentifier), fieldTitle: deref(b.PersonTitle),
		fieldFirstName: deref(b.FirstGivenName), fieldOtherName: deref(b.OtherGivenName), fieldFamilyName: deref(b.FamilyName),
		fieldDateOfBirth: strings.TrimSpace(deref(b.DateOfBirth)), fieldDateAccuracy: strings.TrimSpace(deref(b.DateOfBirthAccuracy)),
		fieldGender: strings.TrimSpace(deref(b.Gender)), fieldUSI: deref(b.Usi),
		fieldEmailPrimary: deref(b.EmailPrimary), fieldEmailSecondary: deref(b.EmailSecondary),
		fieldHomePhone: deref(b.HomePhone), fieldMobilePhone: deref(b.MobilePhone), fieldWorkPhone: deref(b.WorkPhone),
	}

	d := Details{
		StudentIdentifier: values[fieldIdentifier], PersonTitle: values[fieldTitle],
		FirstGivenName: values[fieldFirstName], OtherGivenName: values[fieldOtherName], FamilyName: values[fieldFamilyName],
		Gender: values[fieldGender], USI: values[fieldUSI], USIExempt: b.UsiExempt != nil,
		EmailPrimary: values[fieldEmailPrimary], EmailSecondary: values[fieldEmailSecondary],
		HomePhone: values[fieldHomePhone], MobilePhone: values[fieldMobilePhone], WorkPhone: values[fieldWorkPhone],
	}

	p := problems{}

	if v := values[fieldDateOfBirth]; v != "" {
		t, err := time.Parse(dateLayout, v)
		if err != nil {
			p.add(fieldDateOfBirth, "Enter the date of birth as a date, such as 2001-03-05.")
		} else {
			d.DateOfBirth = &t
			d.DateOfBirthAccuracy = values[fieldDateAccuracy]
		}
	}

	return d, values, p
}

// merge adds the service's problems to the form's own, turning the taken
// errors into messages on their fields.
func merge(p problems, err error) (map[string]string, error) {
	var verr *ValidationError

	switch {
	case err == nil:
	case errors.Is(err, ErrIdentifierTaken):
		p.add(fieldIdentifier, "Another student has this student identifier"+rule("BRDE00026"))
	case errors.Is(err, ErrUSITaken):
		p.add(fieldUSI, "Another student has this USI. Search for it: they may already be enrolled"+rule("BRDG00198"))
	case errors.As(err, &verr):
		for k, v := range verr.Fields {
			p.add(k, v)
		}
	default:
		return nil, err
	}

	return p, nil
}

// GetStudentNewPage shows the form to add a student.
func (s *Service) GetStudentNewPage(ctx context.Context, _ api.GetStudentNewPageRequestObject) (api.GetStudentNewPageResponseObject, error) {
	f := newForm()
	f.New = true

	return s.render(ctx, s.pages.form, http.StatusOK, "Add a student", f)
}

// PostStudentNewPage adds a student from the form, or shows the form again
// with the problems marked.
func (s *Service) PostStudentNewPage(ctx context.Context, req api.PostStudentNewPageRequestObject) (api.PostStudentNewPageResponseObject, error) {
	d, values, formProblems := parseForm(*req.Body)

	var err error

	if len(formProblems) == 0 {
		var st Student

		st, err = s.Create(ctx, d)
		if err == nil {
			return studentPath(st.ID), nil
		}
	} else {
		// Show every problem at once, not only the form's own.
		err = validate(d.normalise(), true, s.today())
	}

	fields, err := merge(formProblems, err)
	if err != nil {
		return nil, err
	}

	f := newForm()
	f.New, f.Values, f.USIExempt, f.Errors = true, values, d.USIExempt, fields

	return s.render(ctx, s.pages.form, http.StatusUnprocessableEntity, "Add a student", f)
}

type studentData struct {
	Detail

	CanManage   bool
	Warnings    []Check
	NeededLater []Check
}

// GetStudentPage shows a student and the checks on their data, and audits
// the view.
func (s *Service) GetStudentPage(ctx context.Context, req api.GetStudentPageRequestObject) (api.GetStudentPageResponseObject, error) {
	d, err := s.Get(ctx, req.Id)
	if errors.Is(err, ErrNotFound) {
		return s.notFound(ctx)
	}

	if err != nil {
		return nil, err
	}

	s.recordViewed(ctx, d.ID, "GetStudentPage")

	data := studentData{Detail: d, CanManage: s.canManage(ctx)}

	for _, c := range d.Checks {
		if c.Severity == SeverityWarning {
			data.Warnings = append(data.Warnings, c)
		} else {
			data.NeededLater = append(data.NeededLater, c)
		}
	}

	// Titles name the student by identifier, not by name: titles are kept
	// in browser history.
	return s.render(ctx, s.pages.student, http.StatusOK, "Student "+d.StudentIdentifier, data)
}

// GetStudentEditPage shows the form to change a student, and audits the
// view: the form shows every detail.
func (s *Service) GetStudentEditPage(ctx context.Context, req api.GetStudentEditPageRequestObject) (api.GetStudentEditPageResponseObject, error) {
	d, err := s.Get(ctx, req.Id)
	if errors.Is(err, ErrNotFound) {
		return s.notFound(ctx)
	}

	if err != nil {
		return nil, err
	}

	s.recordViewed(ctx, d.ID, "GetStudentEditPage")

	return s.render(ctx, s.pages.form, http.StatusOK, "Change student "+d.StudentIdentifier, formFromStudent(d.Student))
}

// PostStudentEditPage saves the form, or shows it again with the problems
// marked. Blank fields are cleared. An unticked checkbox is not sent, so a
// missing usi_exempt means no exemption.
func (s *Service) PostStudentEditPage(ctx context.Context, req api.PostStudentEditPageRequestObject) (api.PostStudentEditPageResponseObject, error) {
	d, values, formProblems := parseForm(*req.Body)

	var err error

	if len(formProblems) == 0 {
		_, err = s.Update(ctx, req.Id, d)
		if err == nil {
			return studentPath(req.Id), nil
		}

		if errors.Is(err, ErrNotFound) {
			return s.notFound(ctx)
		}
	} else {
		err = validate(d.normalise(), false, s.today())
	}

	fields, err := merge(formProblems, err)
	if err != nil {
		return nil, err
	}

	if ok, err := s.Exists(ctx, req.Id); err != nil {
		return nil, err
	} else if !ok {
		return s.notFound(ctx)
	}

	f := newForm()
	f.ID, f.Values, f.USIExempt, f.Errors = req.Id, values, d.USIExempt, fields

	return s.render(ctx, s.pages.form, http.StatusUnprocessableEntity, "Change a student", f)
}
