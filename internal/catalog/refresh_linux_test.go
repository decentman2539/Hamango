package catalog

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRefreshInPlaceRestoredMtime(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "01.cbz")
	path := filepath.Join(root, "01.cbz")
	stamp := time.Unix(1700000000, 100000000)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	before := lib.List()[0]
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Mutate the ZIP DOS date in the local header without changing its length.
	data[12] ^= 1
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	later := stamp
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	report, err := lib.Refresh()
	if err != nil || report.Opened != 1 {
		t.Fatal(report, err)
	}
	after := lib.List()[0]
	if before.digest == after.digest || before.Modified != after.Modified || before.Bytes != after.Bytes {
		t.Fatal("unexpected digest or file attributes")
	}
}
