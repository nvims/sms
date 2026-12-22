package database_test

import (
	"strings"
	"testing"

	"github.com/nvims/sms/internal/platform/database"
)

func TestOpenRejectsBadURLWithoutEchoingIt(t *testing.T) {
	t.Parallel()

	_, err := database.Open(t.Context(), "postgres://u:secret@localhost:notaport/db")
	if err == nil {
		t.Fatal("Open() error = nil, want error")
	}

	if strings.Contains(err.Error(), "secret") {
		t.Errorf("error leaks the password: %v", err)
	}
}

func TestOpenDoesNotConnect(t *testing.T) {
	t.Parallel()

	// Nothing listens on port 1; Open must still succeed.
	pool, err := database.Open(t.Context(), "postgres://u:p@127.0.0.1:1/db")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	pool.Close()
}
