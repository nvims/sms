package health_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/platform/health"
)

type pinger struct{ err error }

func (p pinger) Ping(context.Context) error { return p.err }

func TestHealthzIgnoresDatabase(t *testing.T) {
	t.Parallel()

	h := health.New(pinger{errors.New("down")}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	got, err := h.GetHealthz(t.Context(), api.GetHealthzRequestObject{})
	if err != nil {
		t.Fatal(err)
	}

	if got != (api.GetHealthz200JSONResponse{Status: api.Ok}) {
		t.Errorf("GetHealthz() = %#v, want 200 ok", got)
	}
}

func TestReadyz(t *testing.T) {
	t.Parallel()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	up, err := health.New(pinger{}, log).GetReadyz(t.Context(), api.GetReadyzRequestObject{})
	if err != nil {
		t.Fatal(err)
	}

	if up != (api.GetReadyz200JSONResponse{Status: api.Ok}) {
		t.Errorf("database up: GetReadyz() = %#v, want 200 ok", up)
	}

	down, err := health.New(pinger{errors.New("down")}, log).GetReadyz(t.Context(), api.GetReadyzRequestObject{})
	if err != nil {
		t.Fatal(err)
	}

	if down != (api.GetReadyz503JSONResponse{Status: api.Unavailable}) {
		t.Errorf("database down: GetReadyz() = %#v, want 503 unavailable", down)
	}
}
