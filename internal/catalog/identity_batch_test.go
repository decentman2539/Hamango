package catalog

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

func TestScanIdentityBatchRollbackAndRetry(t *testing.T) {
	root := t.TempDir()
	for i := range 65 {
		fixture(t, root, fmt.Sprintf("%03d.cbz", i))
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	books := make([]Book, 65)
	ids := make(map[string]int, len(books))
	for i := range books {
		id := fmt.Sprintf("%03d", i)
		books[i] = Book{ID: id, LibraryID: lib.primaryID, Source: id + ".cbz", digest: "digest"}
		ids[id] = i
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_identity BEFORE INSERT ON volume_identity
 WHEN NEW.id='064' BEGIN SELECT RAISE(ABORT, 'reject tail identity'); END`); err != nil {
		t.Fatal(err)
	}
	if err := lib.recordDiscoveries(books, ids, scanCommit{runID: "test"}); err == nil {
		t.Fatal("expected tail insert to fail")
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM volume_identity").Scan(&count); err != nil || count != 0 {
		t.Fatalf("rolled back identities: count=%d err=%v", count, err)
	}
	if _, err := db.Exec("DROP TRIGGER reject_identity"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_shelf BEFORE INSERT ON shelf
 WHEN NEW.id='064' BEGIN SELECT RAISE(ABORT, 'reject tail shelf entry'); END`); err != nil {
		t.Fatal(err)
	}
	if err := lib.recordDiscoveries(books, ids, scanCommit{runID: "test"}); err == nil {
		t.Fatal("expected the final shelf entry to fail")
	}
	if err := db.QueryRow("SELECT count(*) FROM shelf_totals").Scan(&count); err != nil || count != 0 {
		t.Fatalf("rolled back totals: count=%d err=%v", count, err)
	}
	if _, err := db.Exec("DROP TRIGGER reject_shelf"); err != nil {
		t.Fatal(err)
	}
	if err := lib.recordDiscoveries(books, ids, scanCommit{runID: "test"}); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT books FROM shelf_totals WHERE library_id=?", lib.primaryID).Scan(&count); err != nil || count != len(books) {
		t.Fatalf("retried total: count=%d err=%v", count, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM volume_identity WHERE source=id||'.cbz' AND digest='digest'").Scan(&count); err != nil || count != len(books) {
		t.Fatalf("retried identities: count=%d err=%v", count, err)
	}
}
