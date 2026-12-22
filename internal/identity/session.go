package identity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/nvims/sms/internal/identity/internal/identitydb"
)

// SessionMiddleware puts the signed-in user, if the request carries a valid
// session cookie, into the request context for Authorize and the handlers.
// It never refuses a request itself: that is Authorize's job.
func (s *Service) SessionMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(SessionCookie)
		if err != nil || c.Value == "" {
			next.ServeHTTP(w, r)

			return
		}

		p, err := s.lookupSession(r.Context(), c.Value)

		switch {
		case err == nil:
			r = r.WithContext(WithPrincipal(r.Context(), p))
		case errors.Is(err, pgx.ErrNoRows):
			// Unknown, expired or idle: carry on as signed out.
		default:
			// Fail closed: carry on as signed out, so access is refused.
			s.log.ErrorContext(r.Context(), "session lookup failed", slog.Any("error", err))
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Service) lookupSession(ctx context.Context, token string) (*Principal, error) {
	hash := hashToken(token)

	row, err := s.q.LookupSession(ctx, identitydb.LookupSessionParams{
		TokenHash:   hash,
		IdleSeconds: s.opts.IdleTimeout.Seconds(),
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // callers check for pgx.ErrNoRows
	}

	roles, err := s.q.UserRoles(ctx, row.UserID)
	if err != nil {
		return nil, fmt.Errorf("load roles: %w", err)
	}

	if err := s.q.TouchSession(ctx, hash); err != nil {
		return nil, fmt.Errorf("touch session: %w", err)
	}

	return NewPrincipal(row.UserID, row.Email, row.DisplayName, roles), nil
}

// startSession creates a session for userID lasting at most ttl and returns
// its cookie. Stale sessions are cleared out at the same time.
func (s *Service) startSession(ctx context.Context, userID uuid.UUID, ttl time.Duration) (*http.Cookie, error) {
	if err := s.q.DeleteStaleSessions(ctx, s.opts.IdleTimeout.Seconds()); err != nil {
		return nil, fmt.Errorf("delete stale sessions: %w", err)
	}

	token, hash := newToken()

	err := s.q.InsertSession(ctx, identitydb.InsertSessionParams{
		TokenHash: hash,
		UserID:    userID,
		ExpiresAt: time.Now().Add(ttl),
	})
	if err != nil {
		return nil, fmt.Errorf("insert session: %w", err)
	}

	return cookie(SessionCookie, token, int(ttl.Seconds())), nil
}
