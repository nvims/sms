package identity

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/audit"
)

// Auditor records security events. *audit.Recorder satisfies it.
type Auditor interface {
	Record(ctx context.Context, e audit.Event) error
}

// Reason codes recorded with access.denied events.
const (
	ReasonNoPermissionDeclared = "no_permission_declared"
	ReasonNotSignedIn          = "not_signed_in"
	ReasonMissingPermission    = "missing_permission"
)

// Authorize returns middleware for the generated strict server that enforces
// the permission each operation declares in the OpenAPI contract. It relies
// on Service.SessionMiddleware having put the signed-in user, if any, in the
// request context.
//
// It denies by default: an operation with no entry in perms is refused (403);
// a non-public operation without a signed-in user is refused (401); and a
// signed-in user without the permission is refused (403). Every refusal is
// recorded as an access.denied audit event.
func Authorize(perms map[string]string, auditor Auditor) api.StrictMiddlewareFunc {
	return func(next api.StrictHandlerFunc, operation string) api.StrictHandlerFunc {
		perm, declared := perms[operation]

		return func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
			p, signedIn := PrincipalFrom(ctx)

			actor := uuid.Nil
			if signedIn {
				actor = p.UserID
			}

			if !declared {
				deny(ctx, auditor, w, http.StatusForbidden, actor, operation, "", ReasonNoPermissionDeclared)

				return nil, nil
			}

			if perm == api.PermissionPublic {
				return next(ctx, w, r, req)
			}

			switch {
			case !signedIn:
				deny(ctx, auditor, w, http.StatusUnauthorized, uuid.Nil, operation, perm, ReasonNotSignedIn)

				return nil, nil
			case perm == api.PermissionSignedIn || p.Has(perm):
				return next(ctx, w, r, req)
			default:
				deny(ctx, auditor, w, http.StatusForbidden, actor, operation, perm, ReasonMissingPermission)

				return nil, nil
			}
		}
	}
}

func deny(ctx context.Context, auditor Auditor, w http.ResponseWriter, status int, actor uuid.UUID, operation, perm, reason string) {
	// The request is refused whether or not the record is stored; Record
	// logs the event itself if storing fails.
	_ = auditor.Record(ctx, audit.Event{
		Type:       audit.AccessDenied,
		Outcome:    audit.Denied,
		ActorID:    actor,
		Operation:  operation,
		Permission: perm,
		Reason:     reason,
		Source:     source,
	})

	http.Error(w, http.StatusText(status), status)
}

// source names this module in audit events and outbox messages.
const source = "identity"
