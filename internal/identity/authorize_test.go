package identity_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/identity"
)

func TestAuthorize(t *testing.T) {
	t.Parallel()

	perms := map[string]string{"Open": api.PermissionPublic, "Secret": "students:read"}

	tests := []struct {
		operation  string
		wantStatus int
		wantCalled bool
	}{
		{"Open", http.StatusOK, true},
		{"Secret", http.StatusUnauthorized, false},
		{"Undeclared", http.StatusForbidden, false},
	}

	for _, tt := range tests {
		t.Run(tt.operation, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer

			called := false
			next := func(context.Context, http.ResponseWriter, *http.Request, any) (any, error) {
				called = true

				return nil, nil
			}

			mw := identity.Authorize(perms, slog.New(slog.NewJSONHandler(&logs, nil)))
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)

			if _, err := mw(next, tt.operation)(r.Context(), w, r, nil); err != nil {
				t.Fatalf("error = %v", err)
			}

			if called != tt.wantCalled {
				t.Errorf("handler called = %v, want %v", called, tt.wantCalled)
			}

			if !tt.wantCalled {
				if w.Code != tt.wantStatus {
					t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
				}

				if !strings.Contains(logs.String(), `"event":"access_denied"`) {
					t.Errorf("no access_denied event logged: %s", logs.String())
				}
			} else if logs.Len() != 0 {
				t.Errorf("unexpected log: %s", logs.String())
			}

			_, _ = io.Copy(io.Discard, w.Body)
		})
	}
}
