package identity

import (
	"context"
	"net/http"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/audit"
)

// Auditor records security events. *audit.Recorder satisfies it.
type Auditor interface {
	Record(ctx context.Context, e audit.Event) error
}

// Reason codes recorded with access_denied events.
const (
	ReasonNoPermissionDeclared = "no_permission_declared"
	ReasonNotSignedIn          = "not_signed_in"
)

// Authorize returns middleware for the generated strict server that enforces
// the permission each operation declares in the OpenAPI contract.
//
// It denies by default: an operation with no entry in perms is refused, and
// until sign-in exists every operation that is not public is refused too.
// Every refusal is recorded as an access.denied audit event.
func Authorize(perms map[string]string, auditor Auditor) api.StrictMiddlewareFunc {
	return func(next api.StrictHandlerFunc, operation string) api.StrictHandlerFunc {
		perm, declared := perms[operation]

		return func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
			switch {
			case !declared:
				deny(ctx, auditor, w, http.StatusForbidden, operation, "", ReasonNoPermissionDeclared)

				return nil, nil
			case perm == api.PermissionPublic:
				return next(ctx, w, r, req)
			default:
				// No sign-in yet (it arrives with OpenID Connect), so no
				// caller can hold a permission.
				deny(ctx, auditor, w, http.StatusUnauthorized, operation, perm, ReasonNotSignedIn)

				return nil, nil
			}
		}
	}
}

func deny(ctx context.Context, auditor Auditor, w http.ResponseWriter, status int, operation, perm, reason string) {
	// The request is refused whether or not the record is stored; Record
	// logs the event itself if storing fails.
	_ = auditor.Record(ctx, audit.Event{
		Type:       audit.AccessDenied,
		Outcome:    audit.Denied,
		Operation:  operation,
		Permission: perm,
		Reason:     reason,
		Source:     "identity",
	})

	http.Error(w, http.StatusText(status), status)
}
