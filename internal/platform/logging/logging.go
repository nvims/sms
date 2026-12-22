// Package logging builds the structured JSON logger used across the service
// and carries the request ID through request contexts.
//
// Never log passwords, tokens, keys or personal details.
package logging

import (
	"context"
	"io"
	"log/slog"
	"time"
)

// KeyRequestID is the attribute name for the per-request correlation ID.
const KeyRequestID = "request_id"

type ctxKey struct{}

// WithRequestID returns a copy of ctx carrying the request ID.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// RequestID returns the request ID in ctx, or "" if there is none.
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(ctxKey{}).(string)

	return id
}

// New returns a JSON logger writing to w at the given level. Timestamps are
// UTC; durations are written as milliseconds under "<key>_ms"; and records
// logged with a context that carries a request ID include it.
func New(w io.Writer, level slog.Leveler) *slog.Logger { //nolint:misspell // slog API name
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			switch {
			case len(groups) == 0 && a.Key == slog.TimeKey && a.Value.Kind() == slog.KindTime:
				a.Value = slog.TimeValue(a.Value.Time().UTC().Truncate(time.Microsecond))
			case a.Value.Kind() == slog.KindDuration:
				ms := float64(a.Value.Duration().Microseconds()) / 1000
				a = slog.Float64(a.Key+"_ms", ms)
			}

			return a
		},
	})

	return slog.New(requestIDHandler{h})
}

// requestIDHandler adds the request ID from the context to every record.
type requestIDHandler struct{ slog.Handler }

func (h requestIDHandler) Handle(ctx context.Context, r slog.Record) error {
	if id := RequestID(ctx); id != "" {
		r.AddAttrs(slog.String(KeyRequestID, id))
	}

	return h.Handler.Handle(ctx, r) //nolint:wrapcheck // pass-through
}

func (h requestIDHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return requestIDHandler{h.Handler.WithAttrs(attrs)}
}

func (h requestIDHandler) WithGroup(name string) slog.Handler {
	return requestIDHandler{h.Handler.WithGroup(name)}
}
