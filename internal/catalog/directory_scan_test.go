package catalog

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestScanDirectoriesPreservesMoveAndUntouchedVolumes(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "A/one.cbz")
	fixture(t, root, "B/keep.cbz")
	fixture(t, root, "C/untouched.cbz")
	// Give the moved volume a unique content digest.
	path := filepath.Join(root, "A", "one.cbz")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("unique"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	var moved, untouched string
	for _, b := range lib.List() {
		switch b.Source {
		case "A/one.cbz":
			moved = b.ID
		case "C/untouched.cbz":
			untouched = b.ID
		}
	}
	if err := os.Rename(path, filepath.Join(root, "B", "one.cbz")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "C", "untouched.cbz")); err != nil {
		t.Fatal(err)
	}
	report, err := lib.ScanLibraryWithProgress(context.Background(), lib.primaryID, false, nil, "A", "B")
	if err != nil || report.Opened != 1 || report.Directories != 2 {
		t.Fatalf("%+v %v", report, err)
	}
	if b, ok := lib.Lookup(moved); !ok || b.Source != "B/one.cbz" {
		t.Fatalf("moved volume: %+v", b)
	}
	if _, ok := lib.Lookup(untouched); !ok {
		t.Fatal("deleted out-of-scope entry")
	}
	fixture(t, root, "B/pending.cbz")
	if _, err := lib.ScanLibraryWithProgress(context.Background(), lib.primaryID, false, nil, "B", "missing"); err == nil {
		t.Fatal("expected directory scan to fail")
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM shelf").Scan(&count); err != nil || count != 3 || len(lib.List()) != 3 {
		t.Fatalf("failed batch changed the shelf: database=%d memory=%d err=%v", count, len(lib.List()), err)
	}
}

func TestScanDirectoriesCopyKeepsOriginalIdentity(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "A/original.cbz")
	contents, err := os.ReadFile(filepath.Join(root, "A", "original.cbz"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	original := lib.List()[0]
	if err := os.Mkdir(filepath.Join(root, "B"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "B", "copy.cbz"), contents, 0600); err != nil {
		t.Fatal(err)
	}
	report, err := lib.ScanLibraryWithProgress(context.Background(), lib.primaryID, false, nil, "B")
	if err != nil || report.Opened != 1 {
		t.Fatalf("%+v %v", report, err)
	}
	books := lib.List()
	if len(books) != 2 || books[0].Source != original.Source || books[0].ID != original.ID || books[1].Source != "B/copy.cbz" || books[1].ID == original.ID {
		t.Fatalf("unexpected identities after copy: %+v", books)
	}
}

func TestScanDirectoriesRollsBackDeletionOnWriteFailure(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "A/old.cbz")
	fixture(t, root, "B/keep.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	old := lib.List()[0]
	if err := os.Remove(filepath.Join(root, "A", "old.cbz")); err != nil {
		t.Fatal(err)
	}
	fixture(t, root, "A/new.cbz")
	path := filepath.Join(root, "A", "new.cbz")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, "replacement"...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER fail_shelf_insert BEFORE INSERT ON shelf BEGIN SELECT RAISE(ABORT, 'test write failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.ScanLibraryWithProgress(context.Background(), lib.primaryID, false, nil, "A"); err == nil {
		t.Fatal("expected write failure")
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM shelf WHERE id=?", old.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("old database row count=%d err=%v", count, err)
	}
	if _, ok := lib.Lookup(old.ID); !ok {
		t.Fatal("failed scan removed the old volume from memory")
	}
	if _, err := db.Exec("DROP TRIGGER fail_shelf_insert"); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.ScanLibraryWithProgress(context.Background(), lib.primaryID, false, nil, "A"); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM shelf WHERE id=?", old.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("old database row count after retry=%d err=%v", count, err)
	}
	if books := lib.List(); len(books) != 2 || books[0].Source != "A/new.cbz" || books[1].Source != "B/keep.cbz" {
		t.Fatalf("unexpected shelf after retry: %+v", books)
	}
}
