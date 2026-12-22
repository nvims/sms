// Package health implements the liveness and readiness probes.
package health

import (
	"context"
	"log/slog"
	"time"

	"github.com/nvims/sms/api"
)

// pingTimeout bounds the readiness check so a hung database cannot hang probes.
const pingTimeout = 2 * time.Second

// Pinger checks that a dependency is reachable. *pgxpool.Pool satisfies it.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Handler serves /healthz and /readyz.
type Handler struct {
	db  Pinger
	log *slog.Logger
}

// New returns a Handler that reports ready only when db answers a ping.
func New(db Pinger, log *slog.Logger) *Handler {
	return &Handler{db: db, log: log}
}

// GetHealthz reports that the process is alive. It checks nothing else.
func (h *Handler) GetHealthz(context.Context, api.GetHealthzRequestObject) (api.GetHealthzResponseObject, error) {
	return api.GetHealthz200JSONResponse{Status: api.Ok}, nil
}

// GetReadyz reports whether the database is reachable. The reason for a
// failure is logged, never returned to the caller.
func (h *Handler) GetReadyz(ctx context.Context, _ api.GetReadyzRequestObject) (api.GetReadyzResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()

	if err := h.db.Ping(ctx); err != nil {
		h.log.WarnContext(ctx, "readiness check failed: database unreachable", slog.Any("error", err))

		return api.GetReadyz503JSONResponse{Status: api.Unavailable}, nil
	}

	return api.GetReadyz200JSONResponse{Status: api.Ok}, nil
}
