package catalog

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mattn/go-sqlite3"
	"mangagopher/internal/scan"
)

// Observe real SQLite accesses on the single application connection.
func observeScanSQL(t *testing.T, db *sql.DB, observe func(op int, table, column string)) {
	t.Helper()
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.Raw(func(driver any) error {
		driver.(*sqlite3.SQLiteConn).RegisterAuthorizer(func(op int, arg1, arg2, _ string) int {
			observe(op, arg1, arg2)
			return sqlite3.SQLITE_OK
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestInitialScanDoesNotRematchPublishedCopies(t *testing.T) {
	root := t.TempDir()
	for i := range 130 {
		fixture(t, root, fmt.Sprintf("%03d.cbz", i))
	}
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	digestReads := 0
	observeScanSQL(t, db, func(op int, table, column string) {
		if op == sqlite3.SQLITE_READ && table == "volume_identity" && column == "digest" {
			digestReads++
		}
	})
	report, err := lib.ScanLibraryWithProgress("", false, func(scan.Progress) {})
	if err != nil || report.Books != 130 || report.Opened != 130 {
		t.Fatalf("initial scan: %+v, %v", report, err)
	}
	if digestReads != 0 {
		t.Errorf("queried candidate digests %d times with no prior identities", digestReads)
	}
	var copies, contents int
	if err := db.QueryRow("SELECT count(*),count(DISTINCT digest) FROM volume_identity").Scan(&copies, &contents); err != nil || copies != 130 || contents != 1 {
		t.Fatalf("persisted %d copies of %d contents: %v", copies, contents, err)
	}
	for _, book := range lib.List() {
		if current, ok := lib.Lookup(book.ID); !ok || current.Source != book.Source || current.Title == "" || current.Added == 0 {
			t.Fatalf("lost published copy: %+v", book)
		}
	}
}

func TestUnchangedScopedScanSkipsTransactionAndDetectsDeletion(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	fixture(t, root, "outside.cbz")
	fixture(t, other, "inside.cbz")
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	source, err := lib.AddLibrary("other", other, true)
	if err != nil {
		t.Fatal(err)
	}
	before := lib.Version()
	original := lib.List()[0]
	if err := os.Remove(original.Path); err != nil {
		t.Fatal(err)
	}
	transactions := 0
	observeScanSQL(t, db, func(op int, action, _ string) {
		if op == sqlite3.SQLITE_TRANSACTION && action == "BEGIN" {
			transactions++
		}
	})
	report, err := lib.ScanLibrary(source.ID, false)
	if err != nil || report.Opened != 0 || report.Books != 1 || lib.Version() != before || transactions != 0 {
		t.Errorf("unchanged scan: %+v, %v, %d transactions", report, err, transactions)
	}
	if err := os.Remove(filepath.Join(other, "inside.cbz")); err != nil {
		t.Fatal(err)
	}
	report, err = lib.ScanLibrary(source.ID, false)
	if err != nil || report.Books != 0 || lib.Version() == before || len(lib.List()) != 1 || lib.List()[0].ID != original.ID {
		t.Fatalf("lost scoped deletion or changed another library: %+v, %v", report, err)
	}
}

func TestInitialScanRetriesOnlyUnpublishedSuffix(t *testing.T) {
	root := t.TempDir()
	for i := range 66 {
		fixture(t, root, fmt.Sprintf("%03d.cbz", i))
	}
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_tail BEFORE INSERT ON volume_identity
 WHEN NEW.source='065.cbz' BEGIN SELECT RAISE(ABORT, 'reject last volume'); END`); err != nil {
		t.Fatal(err)
	}
	scanAll := func() (scan.Report, error) {
		return lib.ScanLibraryWithProgress("", false, func(scan.Progress) {})
	}
	if _, err := scanAll(); err == nil {
		t.Fatal("expected the last batch to roll back")
	}
	published := lib.List()
	if len(published) != 64 {
		t.Fatalf("expected only the committed prefix, got %d volumes", len(published))
	}
	if _, err := db.Exec("DROP TRIGGER reject_tail"); err != nil {
		t.Fatal(err)
	}
	lib, err = Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	report, err := scanAll()
	if err != nil || report.Opened != 2 || report.Books != 66 {
		t.Fatalf("resume: %+v, %v", report, err)
	}
	for _, book := range published {
		if current, ok := lib.Lookup(book.ID); !ok || current.Source != book.Source || current.Added != book.Added {
			t.Fatalf("lost committed volume %q", book.Source)
		}
	}
}
