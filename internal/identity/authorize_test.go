package identity_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/identity"
)

type fakeAuditor struct {
	events []audit.Event
	err    error
}

func (f *fakeAuditor) Record(_ context.Context, e audit.Event) error {
	f.events = append(f.events, e)

	return f.err
}

func TestAuthorize(t *testing.T) {
	t.Parallel()

	perms := map[string]string{"Open": api.PermissionPublic, "Secret": "students:read"}

	tests := []struct {
		operation  string
		wantStatus int
		wantCalled bool
		wantReason string
		wantPerm   string
	}{
		{"Open", http.StatusOK, true, "", ""},
		{"Secret", http.StatusUnauthorized, false, identity.ReasonNotSignedIn, "students:read"},
		{"Undeclared", http.StatusForbidden, false, identity.ReasonNoPermissionDeclared, ""},
	}

	for _, tt := range tests {
		t.Run(tt.operation, func(t *testing.T) {
			t.Parallel()

			// A failing auditor must not change the outcome.
			auditor := &fakeAuditor{err: errors.New("database down")}

			called := false
			next := func(context.Context, http.ResponseWriter, *http.Request, any) (any, error) {
				called = true

				return nil, nil
			}

			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)

			if _, err := identity.Authorize(perms, auditor)(next, tt.operation)(r.Context(), w, r, nil); err != nil {
				t.Fatalf("error = %v", err)
			}

			if called != tt.wantCalled {
				t.Errorf("handler called = %v, want %v", called, tt.wantCalled)
			}

			if tt.wantCalled {
				if len(auditor.events) != 0 {
					t.Errorf("unexpected audit events: %+v", auditor.events)
				}

				return
			}

			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}

			if len(auditor.events) != 1 {
				t.Fatalf("audit events = %d, want 1", len(auditor.events))
			}

			e := auditor.events[0]
			if e.Type != audit.AccessDenied || e.Outcome != audit.Denied || e.Operation != tt.operation ||
				e.Reason != tt.wantReason || e.Permission != tt.wantPerm || e.Source != "identity" {
				t.Errorf("audit event = %+v", e)
			}

			if err := e.Validate(); err != nil {
				t.Errorf("event is invalid: %v", err)
			}
		})
	}
}
