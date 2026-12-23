package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/nvims/sms/internal/identity"
)

// All names and numbers here are synthetic.

// viewCount counts the record.viewed events from the students module for
// operation.
func (e *signInEnv) viewCount(operation string) int {
	e.t.Helper()

	var n int

	err := e.pool.QueryRow(e.t.Context(),
		"SELECT count(*) FROM audit.events WHERE event_type = 'record.viewed' AND source = 'students' AND operation = $1",
		operation).Scan(&n)
	if err != nil {
		e.t.Fatal(err)
	}

	return n
}

func TestIntegrationStudentsAccess(t *testing.T) {
	t.Parallel()

	e := newSignInEnv(t, "")

	if resp, _ := e.page("/students"); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("signed out: GET /students = %d, want 401", resp.StatusCode)
	}

	session := e.signInWithRole("")

	if resp, _ := e.page("/students", session); resp.StatusCode != http.StatusForbidden {
		t.Errorf("no roles: GET /students = %d, want 403", resp.StatusCode)
	}

	if _, body := e.page("/", session); strings.Contains(body, `href="/students"`) {
		t.Error("no roles: the navigation links to students")
	}

	// A viewer can look students up but not add or change them.
	viewer := e.signInWithRole(identity.RoleStudentViewer)

	resp, body := e.page("/students", viewer)
	if resp.StatusCode != http.StatusOK || strings.Contains(body, `href="/students/new"`) {
		t.Errorf("viewer: GET /students = %d, or it offers to add a student", resp.StatusCode)
	}

	if resp, _ := e.page("/students/new", viewer); resp.StatusCode != http.StatusForbidden {
		t.Errorf("viewer: GET /students/new = %d, want 403", resp.StatusCode)
	}

	if status, _, _ := e.postForm("/students/new", url.Values{"family_name": {"Synthetic"}}, viewer); status != http.StatusForbidden {
		t.Errorf("viewer: POST /students/new = %d, want 403", status)
	}

	if status, _ := e.sendJSON(http.MethodPost, "/api/students", viewer, map[string]any{"family_name": "Synthetic", "usi_exempt": false}); status != http.StatusForbidden {
		t.Errorf("viewer: POST /api/students = %d, want 403", status)
	}
}

func TestIntegrationStudents(t *testing.T) {
	t.Parallel()

	e := newSignInEnv(t, "")
	session := e.signInWithRole(identity.RoleStudentOfficer)

	resp, body := e.page("/students", session)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `<a href="/students" aria-current="page">Students</a>`) ||
		!strings.Contains(body, "No students yet.") {
		t.Fatalf("GET /students = %d:\n%s", resp.StatusCode, body)
	}

	if _, body := e.page("/students/new", session); !strings.Contains(body, `<option value="year_month_day" selected>`) ||
		!strings.Contains(body, `name="usi_exempt"`) {
		t.Errorf("add form:\n%s", body)
	}

	// Add a student through the form; the identifier is assigned.
	status, header, body := e.postForm("/students/new", url.Values{
		"first_given_name": {" Testa "}, "family_name": {"Synthetic"}, "date_of_birth": {"2001-03-05"},
		"date_of_birth_accuracy": {"year_month_day"}, "gender": {"female"}, "usi": {"abcde 12345"},
		"email_primary": {"testa@example.com"}, "mobile_phone": {"0412 345 678"}, "home_phone": {"12345"},
	}, session)
	if status != http.StatusSeeOther || !strings.HasPrefix(header.Get("Location"), "/students/") {
		t.Fatalf("POST /students/new = %d %q\n%s", status, header.Get("Location"), body)
	}

	studentPath := header.Get("Location")

	// Rule breaches come back as the form, marked and as typed.
	status, _, body = e.postForm("/students/new", url.Values{
		"first_given_name": {"Qwerty"}, "family_name": {"NULL"}, "date_of_birth": {"5/3/2001"}, "usi": {"ABCDE12345"},
	}, session)
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "BRDE00009") || !strings.Contains(body, "such as 2001-03-05") ||
		!strings.Contains(body, `value="Qwerty"`) || !strings.Contains(body, `aria-invalid="true"`) {
		t.Errorf("form with problems = %d:\n%s", status, body)
	}

	status, _, body = e.postForm("/students/new", url.Values{"family_name": {"Copy"}, "usi": {"ABCDE12345"}}, session)
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "Another student has this USI") {
		t.Errorf("duplicate USI = %d:\n%s", status, body)
	}

	// The student's page shows the details and the checks, and is audited.
	views := e.viewCount("GetStudentPage")

	resp, body = e.page(studentPath, session)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "<h1>Testa Synthetic</h1>") ||
		!strings.Contains(body, "<title>Student 100001") || !strings.Contains(body, "5 March 2001") ||
		!strings.Contains(body, "<code>ABCDE12345</code>") || !strings.Contains(body, "BRDE00012") ||
		!strings.Contains(body, "<dt>Student UID</dt>") || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET %s = %d:\n%s", studentPath, resp.StatusCode, body)
	}

	if got := e.viewCount("GetStudentPage"); got != views+1 {
		t.Errorf("record.viewed events for the page = %d, want %d", got, views+1)
	}

	// The edit form shows every detail, so it is audited as a view too.
	if _, body := e.page(studentPath+"/edit", session); !strings.Contains(body, `value="2001-03-05"`) || e.viewCount("GetStudentEditPage") != 1 {
		t.Errorf("edit form not filled in or not audited:\n%s", body)
	}

	// Change the student: blank fields are cleared, an unticked exemption
	// is not sent.
	if status, _, body := e.postForm(studentPath+"/edit", url.Values{
		"student_identifier": {"100001"}, "first_given_name": {"Testa"}, "family_name": {"Synthetic"},
		"date_of_birth": {""}, "date_of_birth_accuracy": {"year_month_day"}, "usi_exempt": {"on"},
	}, session); status != http.StatusSeeOther {
		t.Fatalf("POST edit = %d\n%s", status, body)
	}

	// The JSON API sees the same student, is audited, and is not cached.
	apiPath := "/api" + studentPath

	var detail struct {
		Student struct {
			Details struct {
				StudentIdentifier string  `json:"student_identifier"`
				Usi               *string `json:"usi"`
				UsiExempt         bool    `json:"usi_exempt"`
				DateOfBirth       *string `json:"date_of_birth"`
			} `json:"details"`
		} `json:"student"`
	}
	if status := e.getJSON(apiPath, session, &detail); status != http.StatusOK || detail.Student.Details.StudentIdentifier != "100001" ||
		detail.Student.Details.Usi != nil || !detail.Student.Details.UsiExempt || detail.Student.Details.DateOfBirth != nil {
		t.Errorf("GET %s = %d %+v", apiPath, status, detail)
	}

	if e.viewCount("GetStudent") != 1 {
		t.Error("the JSON view was not audited")
	}

	resp, _ = e.page(apiPath, session)
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("GET %s Cache-Control = %q, want no-store", apiPath, resp.Header.Get("Cache-Control"))
	}

	// A failed insert uses up a sequence value, so the next student gets
	// 100003: identifiers may have gaps.
	if status, body := e.sendJSON(http.MethodPost, "/api/students", session, map[string]any{
		"family_name": "Second", "date_of_birth": "1990-07-01", "date_of_birth_accuracy": "year_only", "usi_exempt": false,
	}); status != http.StatusCreated || !strings.Contains(body, `"student_identifier":"100003"`) || !strings.Contains(body, `"date_of_birth":"1990-07-01"`) {
		t.Errorf("POST /api/students = %d %s", status, body)
	}

	if status, body := e.sendJSON(http.MethodPost, "/api/students", session, map[string]any{
		"student_identifier": "100001", "family_name": "Third", "usi_exempt": false,
	}); status != http.StatusConflict {
		t.Errorf("POST /api/students with a taken identifier = %d %s", status, body)
	}

	if status, body := e.sendJSON(http.MethodPut, apiPath, session, map[string]any{
		"student_identifier": "100001", "other_given_name": "Mae", "family_name": "Synthetic", "usi_exempt": true,
	}); status != http.StatusUnprocessableEntity || !strings.Contains(body, "BRDG00226") {
		t.Errorf("PUT breaking BRDG00226 = %d %s", status, body)
	}

	// Searching finds students, and each list is audited once, without the
	// search text.
	lists := e.viewCount("GetStudentsPage")

	if _, body := e.page("/students?q=synth", session); !strings.Contains(body, "Synthetic, Testa") || strings.Contains(body, "Second") {
		t.Errorf("search:\n%s", body)
	}

	if got := e.viewCount("GetStudentsPage"); got != lists+1 {
		t.Errorf("record.viewed events for lists = %d, want %d", got, lists+1)
	}

	var stored int
	if err := e.pool.QueryRow(t.Context(),
		"SELECT count(*) FROM audit.events e WHERE e.source = 'students' AND e::text ILIKE '%synth%'").Scan(&stored); err != nil {
		t.Fatal(err)
	}

	if stored != 0 {
		t.Errorf("%d audit events hold the search text or a name", stored)
	}

	// Nothing personal reaches the logs.
	for _, v := range []string{"Synthetic", "Testa", "ABCDE12345", "testa@example.com", "0412 345 678", "2001-03-05"} {
		if strings.Contains(e.logs.String(), v) {
			t.Errorf("the logs contain %q", v)
		}
	}
}
