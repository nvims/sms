package httpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nvims/sms/internal/platform/httpserver"
	"github.com/nvims/sms/internal/platform/logging"
)

func TestRequestIDAndAccessLog(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer

	log := logging.New(&logs, slog.LevelInfo)

	var seen string

	h := httpserver.RequestID(httpserver.AccessLog(log)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = logging.RequestID(r.Context())

		w.WriteHeader(http.StatusTeapot)
	})))

	tests := []struct {
		name     string
		incoming string
		keep     bool
	}{
		{"generated when absent", "", false},
		{"kept when well formed", "proxy-abc.123", true},
		{"replaced when malformed", "bad id\n{\"injected\":1}", false},
	}

	for _, tt := range tests {
		logs.Reset()

		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x?name=secret", nil)
		if tt.incoming != "" {
			r.Header.Set(httpserver.HeaderRequestID, tt.incoming)
		}

		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		got := w.Header().Get(httpserver.HeaderRequestID)
		if got == "" || got != seen {
			t.Errorf("%s: header %q, context %q: want equal and non-empty", tt.name, got, seen)
		}

		if tt.keep != (got == tt.incoming) {
			t.Errorf("%s: request ID = %q (incoming %q)", tt.name, got, tt.incoming)
		}

		var rec map[string]any
		if err := json.Unmarshal(logs.Bytes(), &rec); err != nil {
			t.Fatalf("%s: access log is not one JSON line: %v: %s", tt.name, err, logs.String())
		}

		if rec[logging.KeyRequestID] != got || rec["status"] != float64(http.StatusTeapot) {
			t.Errorf("%s: access log = %v", tt.name, rec)
		}

		if strings.Contains(logs.String(), "secret") {
			t.Errorf("%s: access log contains the query string: %s", tt.name, logs.String())
		}
	}
}

func TestRecover(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer

	h := httpserver.Recover(slog.New(slog.NewJSONHandler(&logs, nil)))(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))

	if w.Code != http.StatusInternalServerError || !strings.Contains(logs.String(), "boom") {
		t.Errorf("status %d, log %s", w.Code, logs.String())
	}
}

func TestServeShutsDownGracefully(t *testing.T) {
	t.Parallel()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	started := make(chan struct{})
	release := make(chan struct{})

	srv := httpserver.New("", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "done")
	}), log)

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)

	go func() { served <- httpserver.Serve(ctx, srv, ln, log, 5*time.Second) }()

	body := make(chan string, 1)

	go func() {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String(), nil)

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			body <- "error: " + err.Error()

			return
		}
		defer func() { _ = resp.Body.Close() }()

		b, _ := io.ReadAll(resp.Body)
		body <- string(b)
	}()

	<-started
	cancel() // stop signal arrives while a request is in flight
	time.Sleep(50 * time.Millisecond)
	close(release)

	if got := <-body; got != "done" {
		t.Errorf("in-flight request got %q, want it to complete", got)
	}

	if err := <-served; err != nil {
		t.Errorf("Serve() error = %v", err)
	}
}

func TestNoStoreIsTheDefault(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		handler http.HandlerFunc
		want    string
	}{
		"handler sets nothing": {func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "{}") }, "no-store"},
		"handler sets its own": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = io.WriteString(w, "body{}")
		}, "no-cache"},
	} {
		rec := httptest.NewRecorder()
		httpserver.NoStore(tt.handler).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))

		if got := rec.Header().Get("Cache-Control"); got != tt.want {
			t.Errorf("%s: Cache-Control = %q, want %q", name, got, tt.want)
		}
	}
}
