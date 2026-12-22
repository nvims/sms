package identity_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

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

	perms := map[string]string{
		"Open":       api.PermissionPublic,
		"AnyUser":    api.PermissionSignedIn,
		"ManageRole": identity.PermRolesManage,
	}

	admin := identity.NewPrincipal(uuid.Must(uuid.NewV7()), "", "", []string{identity.RoleAdministrator})
	noRoles := identity.NewPrincipal(uuid.Must(uuid.NewV7()), "", "", nil)

	tests := []struct {
		name       string
		operation  string
		principal  *identity.Principal
		wantStatus int
		wantCalled bool
		wantReason string
		wantPerm   string
	}{
		{"public, signed out", "Open", nil, http.StatusOK, true, "", ""},
		{"signed_in, signed out", "AnyUser", nil, http.StatusUnauthorized, false, identity.ReasonNotSignedIn, api.PermissionSignedIn},
		{"signed_in, no roles", "AnyUser", noRoles, http.StatusOK, true, "", ""},
		{"permission, signed out", "ManageRole", nil, http.StatusUnauthorized, false, identity.ReasonNotSignedIn, identity.PermRolesManage},
		{"permission, no roles", "ManageRole", noRoles, http.StatusForbidden, false, identity.ReasonMissingPermission, identity.PermRolesManage},
		{"permission, granted", "ManageRole", admin, http.StatusOK, true, "", ""},
		{"undeclared operation", "Undeclared", admin, http.StatusForbidden, false, identity.ReasonNoPermissionDeclared, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// A failing auditor must not change the outcome.
			auditor := &fakeAuditor{err: errors.New("database down")}

			called := false
			next := func(context.Context, http.ResponseWriter, *http.Request, any) (any, error) {
				called = true

				return nil, nil
			}

			w := httptest.NewRecorder()

			ctx := t.Context()
			if tt.principal != nil {
				ctx = identity.WithPrincipal(ctx, tt.principal)
			}

			r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)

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

			wantActor := uuid.Nil
			if tt.principal != nil {
				wantActor = tt.principal.UserID
			}

			if e.ActorID != wantActor {
				t.Errorf("audit actor = %s, want %s", e.ActorID, wantActor)
			}

			if err := e.Validate(); err != nil {
				t.Errorf("event is invalid: %v", err)
			}
		})
	}
}

func TestRoles(t *testing.T) {
	t.Parallel()

	if !identity.RoleExists(identity.RoleAdministrator) || identity.RoleExists("superuser") {
		t.Error("RoleExists is wrong")
	}

	// An unknown role (e.g. removed from code but still assigned) grants nothing.
	p := identity.NewPrincipal(uuid.Nil, "", "", []string{"retired_role"})
	if len(p.Permissions()) != 0 {
		t.Errorf("unknown role granted %v", p.Permissions())
	}
}
