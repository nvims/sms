package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/nvims/sms/internal/identity"
)

// postForm posts an HTML form, as a browser on the same origin would.
func (e *signInEnv) postForm(path string, form url.Values, session *http.Cookie) (int, http.Header, string) {
	e.t.Helper()

	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodPost, e.app.URL+path, strings.NewReader(form.Encode()))
	if err != nil {
		e.t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(&http.Cookie{Name: session.Name, Value: session.Value}) //nolint:gosec // request cookie: attributes do not apply

	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, resp.Header, string(body)
}

// getJSON fetches path and decodes the JSON reply into v when it is 200.
func (e *signInEnv) getJSON(path string, session *http.Cookie, v any) int {
	e.t.Helper()

	resp := e.do(http.MethodGet, e.app.URL+path, []*http.Cookie{session}, nil) //nolint:bodyclose // closed by do via t.Cleanup
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
			e.t.Fatal(err)
		}
	}

	return resp.StatusCode
}

// signInWithRole grants role to the fake provider's synthetic user, then
// signs in and returns the session cookie.
func (e *signInEnv) signInWithRole(role string) *http.Cookie {
	e.t.Helper()

	if role != "" {
		var out bytes.Buffer
		if code := run(e.t.Context(), []string{"roles", "grant", e.idp.Issuer, "synthetic-user-1", role},
			envWith(e.dbURL), &out, io.Discard); code != 0 {
			e.t.Fatalf("sms roles grant = %d: %s", code, out.String())
		}
	}

	resp := e.signIn() //nolint:bodyclose // closed by do via t.Cleanup

	session := cookieNamed(resp, identity.SessionCookie)
	if session == nil {
		e.t.Fatalf("no session cookie; callback = %d", resp.StatusCode)
	}

	return session
}

func TestIntegrationCatalogueAccess(t *testing.T) {
	t.Parallel()

	e := newSignInEnv(t, "")

	if resp, _ := e.page("/catalogue"); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("signed out: GET /catalogue = %d, want 401", resp.StatusCode)
	}

	session := e.signInWithRole("")

	if resp, _ := e.page("/catalogue", session); resp.StatusCode != http.StatusForbidden {
		t.Errorf("no roles: GET /catalogue = %d, want 403", resp.StatusCode)
	}

	if _, body := e.page("/", session); strings.Contains(body, `href="/catalogue"`) {
		t.Error("no roles: the navigation links to the catalogue")
	}

	if status, _, _ := e.postForm("/catalogue/new", url.Values{"reference_number": {"BSB50120"}, "name": {"T"}, "kind": {"subject"}}, session); status != http.StatusForbidden {
		t.Errorf("no roles: POST /catalogue/new = %d, want 403", status)
	}
}

// sendJSON sends v as JSON with method and returns the status and reply.
func (e *signInEnv) sendJSON(method, path string, session *http.Cookie, v any) (int, string) {
	e.t.Helper()

	b, err := json.Marshal(v)
	if err != nil {
		e.t.Fatal(err)
	}

	req, err := http.NewRequestWithContext(e.t.Context(), method, e.app.URL+path, bytes.NewReader(b))
	if err != nil {
		e.t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: session.Name, Value: session.Value}) //nolint:gosec // request cookie: attributes do not apply

	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(body)
}

func TestIntegrationCatalogue(t *testing.T) {
	t.Parallel()

	e := newSignInEnv(t, "")
	session := e.signInWithRole(identity.RoleCatalogueManager)

	resp, body := e.page("/catalogue", session)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `<a href="/catalogue" aria-current="page">Catalogue</a>`) {
		t.Fatalf("GET /catalogue = %d; navigation link missing or not current:\n%s", resp.StatusCode, body)
	}

	if !strings.Contains(body, "Nothing matches.") || !strings.Contains(body, `href="/catalogue/new"`) {
		t.Error("empty catalogue page lacks its empty state or the add link")
	}

	// Adding starts with a choice of program or subject; each form shows
	// only its own fields.
	if _, body := e.page("/catalogue/new", session); !strings.Contains(body, `href="/catalogue/new?kind=program"`) ||
		!strings.Contains(body, `href="/catalogue/new?kind=subject"`) {
		t.Errorf("choose kind page:\n%s", body)
	}

	if _, body := e.page("/catalogue/new?kind=subject", session); strings.Contains(body, `name="program_type"`) ||
		!strings.Contains(body, `name="field_of_education"`) {
		t.Errorf("subject form shows program fields or lacks subject ones:\n%s", body)
	}

	if _, body := e.page("/catalogue/new?kind=program", session); !strings.Contains(body, `<option value="higher_qual_self_acc">`) {
		t.Errorf("program form lacks program types:\n%s", body)
	}

	// Add a program and a subject through the forms.
	status, header, _ := e.postForm("/catalogue/new", url.Values{
		"kind": {"program"}, "reference_number": {" BSB50120 "}, "name": {"Diploma of Business"}, "nominal_hours": {"1200"},
		"program_type": {"nat_accredited_qual"}, "level_of_education": {"dip"}, "vocational": {"yes"}, "active": {"on"},
	}, session)
	if status != http.StatusSeeOther || !strings.HasPrefix(header.Get("Location"), "/catalogue/") {
		t.Fatalf("POST /catalogue/new = %d %q", status, header.Get("Location"))
	}

	progPath := header.Get("Location")

	if status, _, body := e.postForm("/catalogue/new", url.Values{
		"kind": {"subject"}, "reference_number": {"BSBOPS501"}, "name": {"Manage business resources"},
	}, session); status != http.StatusSeeOther {
		t.Fatalf("POST /catalogue/new (subject) = %d\n%s", status, body)
	}

	// Rule breaches, bad numbers and a duplicate come back as the form, marked
	// and as typed.
	status, _, body = e.postForm("/catalogue/new", url.Values{
		"kind": {"program"}, "reference_number": {"LOCAL1"}, "name": {"Forklift refresher"}, "nominal_hours": {"6001"},
	}, session)
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "BRDG00089") || !strings.Contains(body, `aria-invalid="true"`) ||
		!strings.Contains(body, `value="Forklift refresher"`) {
		t.Errorf("program over 6000 hours = %d:\n%s", status, body)
	}

	status, _, body = e.postForm("/catalogue/new", url.Values{
		"kind": {"program"}, "reference_number": {"LOCAL1"}, "name": {"Forklift refresher"}, "nominal_hours": {"ten"}, "vocational": {"maybe"},
	}, session)
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "whole number") || !strings.Contains(body, "Choose yes or no.") {
		t.Errorf("unparseable form = %d:\n%s", status, body)
	}

	status, _, body = e.postForm("/catalogue/new", url.Values{
		"kind": {"subject"}, "reference_number": {"bsb50120"}, "name": {"Copy"},
	}, session)
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "already in the catalogue") {
		t.Errorf("duplicate reference number = %d", status)
	}

	// Add the subject to the program as an elective.
	status, header, _ = e.postForm(progPath+"/subjects", url.Values{"subject_reference_number": {"bsbops501"}, "core": {"elective"}}, session)
	if status != http.StatusSeeOther || header.Get("Location") != progPath {
		t.Fatalf("POST subjects = %d %q", status, header.Get("Location"))
	}

	status, _, body = e.postForm(progPath+"/subjects", url.Values{"subject_reference_number": {"NOPE999"}, "core": {"core"}}, session)
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "There is no subject with this reference number") {
		t.Errorf("unknown subject = %d", status)
	}

	// The program's page shows its details, subjects and checks.
	resp, body = e.page(progPath, session)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "BSB50120 Diploma of Business") ||
		!strings.Contains(body, "BSBOPS501") || !strings.Contains(body, "<td>Elective</td>") ||
		!strings.Contains(body, "Nationally accredited qualification") || !strings.Contains(body, "BRDG00084") ||
		!strings.Contains(body, "<dt>Offering UID</dt>") {
		t.Fatalf("GET %s = %d:\n%s", progPath, resp.StatusCode, body)
	}

	// The JSON API sees the same catalogue.
	var list struct {
		Products []struct {
			ID              string `json:"id"`
			ReferenceNumber string `json:"reference_number"`
		} `json:"products"`
		Truncated bool `json:"truncated"`
	}
	if status := e.getJSON("/api/catalogue/products?kind=subject", session, &list); status != http.StatusOK ||
		len(list.Products) != 1 || list.Products[0].ReferenceNumber != "BSBOPS501" {
		t.Fatalf("GET /api/catalogue/products?kind=subject = %d %+v", status, list)
	}

	apiPath := "/api" + strings.Replace(progPath, "/catalogue/", "/catalogue/products/", 1)

	// A PUT replaces every detail and is held to the same rules.
	if status, body := e.sendJSON(http.MethodPut, apiPath, session, map[string]any{
		"name": "Diploma of Business", "nominal_hours": 1200, "program_type": "other_program", "level_of_education": "dip", "active": true,
	}); status != http.StatusUnprocessableEntity || !strings.Contains(body, "BRDG00086") {
		t.Errorf("PUT breaking BRDG00086 = %d %s", status, body)
	}

	if status, body := e.sendJSON(http.MethodPut, apiPath, session, map[string]any{
		"name": "Diploma of Business", "nominal_hours": 1200, "program_type": "nat_accredited_qual", "level_of_education": "dip",
		"vocational": true, "occupation_identifier": "511111", "active": true,
	}); status != http.StatusOK || !strings.Contains(body, `"occupation_identifier":"511111"`) {
		t.Errorf("PUT = %d %s", status, body)
	}

	// Stop offering the program through the form: an unticked checkbox is
	// not sent. Blank fields clear what was recorded.
	if status, _, body := e.postForm(progPath+"/edit", url.Values{"name": {"Diploma of Business"}, "nominal_hours": {"1200"}}, session); status != http.StatusSeeOther {
		t.Fatalf("POST edit = %d\n%s", status, body)
	}

	var detail struct {
		Product struct {
			Details struct {
				Active      bool    `json:"active"`
				ProgramType *string `json:"program_type"`
			} `json:"details"`
		} `json:"product"`
		Subjects []struct {
			Core bool `json:"core"`
		} `json:"subjects"`
		Checks []struct {
			Rule     string `json:"rule"`
			Severity string `json:"severity"`
		} `json:"checks"`
		OfferingID        string   `json:"offering_id"`
		ParentOfferingIDs []string `json:"parent_offering_ids"`
	}
	if status := e.getJSON(apiPath, session, &detail); status != http.StatusOK || detail.Product.Details.Active ||
		detail.Product.Details.ProgramType != nil || len(detail.Subjects) != 1 || detail.Subjects[0].Core || len(detail.Checks) != 5 ||
		uuid.Validate(detail.OfferingID) != nil || detail.ParentOfferingIDs == nil || len(detail.ParentOfferingIDs) != 0 {
		t.Errorf("JSON detail = %d %+v", status, detail)
	}

	// Unknown and malformed IDs.
	if resp, body := e.page("/catalogue/"+uuid.Must(uuid.NewV7()).String(), session); resp.StatusCode != http.StatusNotFound ||
		!strings.Contains(body, "Training product not found") {
		t.Errorf("unknown product page = %d", resp.StatusCode)
	}

	if resp, _ := e.page("/catalogue/not-a-uuid", session); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("malformed id = %d, want 400", resp.StatusCode)
	}

	// Remove the subject again.
	subjectID := lookupID(t, e, session, "BSBOPS501")
	if status, header, _ := e.postForm(progPath+"/subjects/"+subjectID+"/remove", nil, session); status != http.StatusSeeOther || header.Get("Location") != progPath {
		t.Errorf("remove subject = %d %q", status, header.Get("Location"))
	}

	// Every change and view reached the audit trail.
	if _, err := e.relay.ProcessBatch(t.Context()); err != nil {
		t.Fatal(err)
	}

	var created, changed, viewed int
	if err := e.pool.QueryRow(t.Context(), `
		SELECT count(*) FILTER (WHERE event_type = 'record.created'),
		       count(*) FILTER (WHERE event_type = 'record.changed'),
		       count(*) FILTER (WHERE event_type = 'record.viewed')
		FROM audit.events WHERE source = 'catalogue' AND record_type = 'training_product' AND actor_id IS NOT NULL`).
		Scan(&created, &changed, &viewed); err != nil {
		t.Fatal(err)
	}

	// Changed: subject added, JSON PUT, form edit, subject removed. Viewed:
	// the page and the JSON detail.
	if created != 2 || changed != 4 || viewed != 2 {
		t.Errorf("audit: %d created, %d changed, %d viewed; want 2, 4, 2", created, changed, viewed)
	}
}

func lookupID(t *testing.T, e *signInEnv, session *http.Cookie, ref string) string {
	t.Helper()

	var list struct {
		Products []struct {
			ID string `json:"id"`
		} `json:"products"`
	}
	if status := e.getJSON("/api/catalogue/products?q="+ref, session, &list); status != http.StatusOK || len(list.Products) != 1 {
		t.Fatalf("lookup %s = %d %+v", ref, status, list)
	}

	return list.Products[0].ID
}
