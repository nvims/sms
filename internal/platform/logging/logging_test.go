package logging_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nvims/sms/internal/platform/logging"
)

func TestNewWritesUTCJSONWithRequestID(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	log := logging.New(&buf, slog.LevelInfo)
	ctx := logging.WithRequestID(context.Background(), "req-123")
	log.InfoContext(ctx, "hello", slog.Duration("took", 1500*time.Microsecond))

	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("output is not JSON: %v: %s", err, buf.String())
	}

	if rec[logging.KeyRequestID] != "req-123" {
		t.Errorf("request_id = %v, want req-123", rec[logging.KeyRequestID])
	}

	if rec["took_ms"] != 1.5 {
		t.Errorf("took_ms = %v, want 1.5", rec["took_ms"])
	}

	ts, _ := rec["time"].(string)
	if !strings.HasSuffix(ts, "Z") {
		t.Errorf("time %q is not UTC", ts)
	}

	if _, err := time.Parse(time.RFC3339Nano, ts); err != nil {
		t.Errorf("time %q is not RFC 3339: %v", ts, err)
	}
}

func TestNoRequestIDWithoutContext(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	logging.New(&buf, slog.LevelInfo).Info("hello")

	if strings.Contains(buf.String(), logging.KeyRequestID) {
		t.Errorf("unexpected request_id in %s", buf.String())
	}
}
