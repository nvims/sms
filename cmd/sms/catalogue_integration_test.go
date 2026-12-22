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

	if status, _, _ := e.postForm("/catalogue/new", url.Values{"code": {"BSB50120"}, "title": {"T"}, "kind": {"unit"}}, session); status != http.StatusForbidden {
		t.Errorf("no roles: POST /catalogue/new = %d, want 403", status)
	}
}

func TestIntegrationCatalogue(t *testing.T) {
	t.Parallel()

	e := newSignInEnv(t, "")
	session := e.signInWithRole(identity.RoleCatalogueManager)

	resp, body := e.page("/catalogue", session)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `<a href="/catalogue" aria-current="page">Catalogue</a>`) {
		t.Fatalf("GET /catalogue = %d; navigation link missing or not current:\n%s", resp.StatusCode, body)
	}

	if !strings.Contains(body, "No training products match.") || !strings.Contains(body, `href="/catalogue/new"`) {
		t.Error("empty catalogue page lacks its empty state or the add link")
	}

	// Add a qualification and a unit through the form.
	status, header, _ := e.postForm("/catalogue/new",
		url.Values{"code": {" bsb50120 "}, "title": {"Diploma of Business"}, "kind": {"qualification"}}, session)
	if status != http.StatusSeeOther || !strings.HasPrefix(header.Get("Location"), "/catalogue/") {
		t.Fatalf("POST /catalogue/new = %d %q", status, header.Get("Location"))
	}

	qualPath := header.Get("Location")

	if status, _, _ := e.postForm("/catalogue/new",
		url.Values{"code": {"BSBOPS501"}, "title": {"Manage business resources"}, "kind": {"unit"}}, session); status != http.StatusSeeOther {
		t.Fatalf("POST /catalogue/new (unit) = %d", status)
	}

	// Invalid input and a duplicate code come back as the form, marked.
	status, _, body = e.postForm("/catalogue/new", url.Values{"code": {"BSB50120"}, "title": {""}, "kind": {"unit"}}, session)
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "Enter a title.") || !strings.Contains(body, `aria-invalid="true"`) {
		t.Errorf("invalid form = %d:\n%s", status, body)
	}

	status, _, body = e.postForm("/catalogue/new", url.Values{"code": {"BSB50120"}, "title": {"Copy"}, "kind": {"qualification"}}, session)
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "already in the catalogue") {
		t.Errorf("duplicate code = %d", status)
	}

	// Add the unit to the qualification as an elective.
	status, header, _ = e.postForm(qualPath+"/units", url.Values{"unit_code": {"bsbops501"}, "core": {"elective"}}, session)
	if status != http.StatusSeeOther || header.Get("Location") != qualPath {
		t.Fatalf("POST units = %d %q", status, header.Get("Location"))
	}

	status, _, body = e.postForm(qualPath+"/units", url.Values{"unit_code": {"NOPE999"}, "core": {"core"}}, session)
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "There is no unit with this code") {
		t.Errorf("unknown unit = %d", status)
	}

	resp, body = e.page(qualPath, session)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "BSB50120 Diploma of Business") ||
		!strings.Contains(body, "BSBOPS501") || !strings.Contains(body, "<td>Elective</td>") {
		t.Fatalf("GET %s = %d:\n%s", qualPath, resp.StatusCode, body)
	}

	// The JSON API sees the same catalogue.
	var list struct {
		Products []struct {
			ID   string `json:"id"`
			Code string `json:"code"`
		} `json:"products"`
		Truncated bool `json:"truncated"`
	}
	if status := e.getJSON("/api/catalogue/products?kind=unit", session, &list); status != http.StatusOK ||
		len(list.Products) != 1 || list.Products[0].Code != "BSBOPS501" {
		t.Fatalf("GET /api/catalogue/products?kind=unit = %d %+v", status, list)
	}

	// Stop offering the qualification: an unticked checkbox is not sent.
	if status, _, _ := e.postForm(qualPath+"/edit", url.Values{"title": {"Diploma of Business"}}, session); status != http.StatusSeeOther {
		t.Fatalf("POST edit = %d", status)
	}

	var detail struct {
		Product struct {
			Active bool `json:"active"`
		} `json:"product"`
		Units []struct {
			Core bool `json:"core"`
		} `json:"units"`
	}
	if status := e.getJSON("/api"+strings.Replace(qualPath, "/catalogue/", "/catalogue/products/", 1), session, &detail); status != http.StatusOK ||
		detail.Product.Active || len(detail.Units) != 1 || detail.Units[0].Core {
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

	// Remove the unit again.
	unitID := lookupID(t, e, session, "BSBOPS501")
	if status, header, _ := e.postForm(qualPath+"/units/"+unitID+"/remove", nil, session); status != http.StatusSeeOther || header.Get("Location") != qualPath {
		t.Errorf("remove unit = %d %q", status, header.Get("Location"))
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

	// Changed: unit added, offered unticked, unit removed. Viewed: the page
	// and the JSON detail.
	if created != 2 || changed != 3 || viewed != 2 {
		t.Errorf("audit: %d created, %d changed, %d viewed; want 2, 3, 2", created, changed, viewed)
	}
}

func lookupID(t *testing.T, e *signInEnv, session *http.Cookie, code string) string {
	t.Helper()

	var list struct {
		Products []struct {
			ID   string `json:"id"`
			Code string `json:"code"`
		} `json:"products"`
	}
	if status := e.getJSON("/api/catalogue/products?q="+code, session, &list); status != http.StatusOK || len(list.Products) != 1 {
		t.Fatalf("lookup %s = %d %+v", code, status, list)
	}

	return list.Products[0].ID
}
