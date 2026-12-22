package main

import (
	"bytes"
	"testing"
)

func TestRun(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	if err := run(&buf); err != nil {
		t.Fatalf("run() error = %v", err)
	}

	if got, want := buf.String(), "nvims sms\n"; got != want {
		t.Errorf("run() wrote %q, want %q", got, want)
	}
}
