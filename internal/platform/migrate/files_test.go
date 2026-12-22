package migrate

import (
	"io/fs"
	"regexp"
	"testing"
)

func TestEmbeddedMigrationFileNames(t *testing.T) {
	t.Parallel()

	names, err := fs.Glob(embedded, "sql/*")
	if err != nil {
		t.Fatal(err)
	}

	if len(names) == 0 {
		t.Fatal("no migrations embedded")
	}

	valid := regexp.MustCompile(`^sql/\d{5}_[a-z0-9_]+\.sql$`)
	for _, n := range names {
		if !valid.MatchString(n) {
			t.Errorf("migration %q must be named NNNNN_lower_snake_case.sql", n)
		}
	}
}
