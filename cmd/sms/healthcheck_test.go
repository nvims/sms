package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nvims/sms/internal/platform/config"
)

func TestHealthzURL(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		":8080":          "http://127.0.0.1:8080/healthz",
		"0.0.0.0:8080":   "http://127.0.0.1:8080/healthz",
		"[::]:8080":      "http://127.0.0.1:8080/healthz",
		"127.0.0.1:9000": "http://127.0.0.1:9000/healthz",
		"[::1]:8080":     "http://[::1]:8080/healthz",
	}

	for addr, want := range tests {
		got, err := healthzURL(addr)
		if err != nil || got != want {
			t.Errorf("healthzURL(%q) = %q, %v; want %q", addr, got, err, want)
		}
	}

	if _, err := healthzURL("no-port"); err == nil {
		t.Error("healthzURL(no-port) error = nil, want error")
	}
}

func TestHealthcheckCommand(t *testing.T) {
	t.Parallel()

	var status atomic.Int32

	status.Store(http.StatusOK)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)

			return
		}

		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()

	getenv := func(k string) string {
		switch k {
		case config.EnvDatabaseURL:
			return "postgres://u:p@127.0.0.1:1/db"
		case config.EnvHTTPAddr:
			return strings.TrimPrefix(srv.URL, "http://")
		}

		return ""
	}

	var out, errOut bytes.Buffer
	if code := run(t.Context(), []string{"healthcheck"}, getenv, &out, &errOut); code != 0 {
		t.Errorf("healthy server: exit %d, stderr %q", code, errOut.String())
	}

	status.Store(http.StatusServiceUnavailable)

	errOut.Reset()

	if code := run(t.Context(), []string{"healthcheck"}, getenv, &out, &errOut); code != 1 {
		t.Errorf("unhealthy server: exit %d, want 1", code)
	}

	if !strings.Contains(errOut.String(), "status 503") {
		t.Errorf("stderr = %q, want it to report the status", errOut.String())
	}
}
