package identity

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/nvims/sms/api"
)

// Authorize returns middleware for the generated strict server that enforces
// the permission each operation declares in the OpenAPI contract.
//
// It denies by default: an operation with no entry in perms is refused, and
// until sign-in exists every operation that is not public is refused too.
// Every refusal is logged as an access_denied security event.
func Authorize(perms map[string]string, log *slog.Logger) api.StrictMiddlewareFunc {
	return func(next api.StrictHandlerFunc, operation string) api.StrictHandlerFunc {
		perm, declared := perms[operation]

		return func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
			switch {
			case !declared:
				deny(ctx, log, w, http.StatusForbidden, operation, "", "operation declares no permission")

				return nil, nil
			case perm == api.PermissionPublic:
				return next(ctx, w, r, req)
			default:
				// No sign-in yet (it arrives with OpenID Connect), so no
				// caller can hold a permission.
				deny(ctx, log, w, http.StatusUnauthorized, operation, perm, "not signed in")

				return nil, nil
			}
		}
	}
}

func deny(ctx context.Context, log *slog.Logger, w http.ResponseWriter, status int, operation, perm, reason string) {
	log.WarnContext(ctx, "access denied",
		slog.String("event", "access_denied"),
		slog.String("operation", operation),
		slog.String("permission", perm),
		slog.String("reason", reason))
	http.Error(w, http.StatusText(status), status)
}
