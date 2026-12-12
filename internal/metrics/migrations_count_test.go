package metrics

import (
	"io/fs"
	"testing"
)

// migrationFileCount is the number of embedded migration files, which is the
// number of ledger rows a fresh metrics.db ends up with. Counting the files keeps
// the ledger test valid as each feature adds its own migration. It exists only
// for the metrics package's tests.
func migrationFileCount(t *testing.T) int {
	t.Helper()
	files, err := fs.Glob(embeddedMigrations(), "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	return len(files)
}
