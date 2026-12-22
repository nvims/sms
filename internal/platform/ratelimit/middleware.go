package ratelimit

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/nvims/sms/api"
)

// Middleware returns middleware for the generated strict server that limits
// each operation by the class it declares in the contract (classes, keyed by
// operation name, from api.RateLimits). Operations with no class, or class
// api.RateLimitNone, pass straight through.
//
// A refused request gets 429 Too Many Requests with a Retry-After header.
// Refusals are logged at warning level, once per burst per client, without
// the client's address: addresses are personal details, and the reverse
// proxy's own logs hold them.
func Middleware(classes map[string]string, l *Limiter, trusted []netip.Prefix, log *slog.Logger) api.StrictMiddlewareFunc {
	return func(next api.StrictHandlerFunc, operation string) api.StrictHandlerFunc {
		class := classes[operation]
		if class == "" || class == api.RateLimitNone {
			return next
		}

		return func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
			d := l.Allow(class, ClientAddr(r, trusted))

			if d.Overflow {
				log.WarnContext(ctx, "rate limiter is full; request let through unlimited",
					slog.String("operation", operation), slog.String("class", class))
			}

			if d.Allowed {
				return next(ctx, w, r, req)
			}

			if d.FirstRefusal {
				log.WarnContext(ctx, "rate limit exceeded",
					slog.String("operation", operation), slog.String("class", class))
			}

			secs := int(math.Ceil(d.RetryAfter.Seconds()))
			w.Header().Set("Retry-After", strconv.Itoa(max(secs, 1)))
			http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)

			return nil, nil
		}
	}
}
