package catalog

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mattn/go-sqlite3"
	"hamango/internal/scan"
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
	report, err := lib.ScanLibraryWithProgress(context.Background(), "", false, func(scan.Progress) {})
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

func TestUnchangedScanScopes(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	archiveFixture(t, root, "S/a.cbz", "a")
	archiveFixture(t, root, "S/b.cbz", "b")
	archiveFixture(t, root, "S-2/a.cbz", "c")
	archiveFixture(t, other, "S/a.cbz", "other")
	if err := os.Link(filepath.Join(root, "S/b.cbz"), filepath.Join(root, "S/link.cbz")); err != nil {
		t.Fatal(err)
	}
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lib.AddLibrary("other", other, false); err != nil {
		t.Fatal(err)
	}
	before := lib.Version()
	transactions := 0
	observeScanSQL(t, db, func(op int, action, _ string) {
		if op == sqlite3.SQLITE_TRANSACTION && action == "BEGIN" {
			transactions++
		}
	})
	for _, tc := range []struct {
		name string
		n    int
		do   func() (scan.Report, error)
	}{
		{"multi", 5, lib.Refresh},
		{"mixed", 4, func() (scan.Report, error) {
			return lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{"S", "S-2"})
		}},
		{"reverse", 4, func() (scan.Report, error) {
			return lib.ScanLibraryWithProgress(context.Background(), lib.primaryID, false, nil, "S-2", "S")
		}},
		{"link", 2, func() (scan.Report, error) {
			return lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{"S/link.cbz"})
		}},
		{"directory", 3, func() (scan.Report, error) {
			return lib.ScanLibraryWithProgress(context.Background(), lib.primaryID, false, nil, "S")
		}},
		{"file", 1, func() (scan.Report, error) {
			return lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{"S/a.cbz"})
		}},
		{"missing", 0, func() (scan.Report, error) {
			return lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{"missing.cbz"})
		}},
	} {
		transactions = 0
		r, err := tc.do()
		if err != nil || len(r.Errors) != 0 || r.Opened != 0 || r.Books != tc.n || lib.Version() != before || transactions != 0 {
			t.Errorf("%s: %+v, %v, transactions=%d, version changed=%v", tc.name, r, err, transactions, lib.Version() != before)
		}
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
		return lib.ScanLibraryWithProgress(context.Background(), "", false, func(scan.Progress) {})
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

func TestScanGroupsSeparateInterleavedLibraries(t *testing.T) {
	lib := &Library{}
	var books []Book
	for i, library := range []string{"A", "B", "A", "B", "A", "B"} {
		books = append(books, Book{ID: fmt.Sprint(i), LibraryID: library})
	}
	lib.publishBooks(books, nil, false)
	if len(lib.order) != 2 {
		t.Fatal(lib.order)
	}
	for library, positions := range lib.order {
		if len(positions) != 3 {
			t.Fatal(positions)
		}
		for _, i := range positions {
			if lib.books[i].LibraryID != library {
				t.Fatal("interleaved startup row in wrong library")
			}
		}
	}
}

func TestScanChangesPublishesOnlyNewOrReplacedBook(t *testing.T) {
	root := t.TempDir()
	for i := range 48 {
		archiveFixture(t, root, fmt.Sprintf("S/%02d.cbz", i), fmt.Sprint(i))
	}
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	setImageLibrary(t, lib, lib.primaryID, true)
	changes := lib.FileChanges()
	<-changes
	oldLookup := lib.SeriesLookup()
	old := lib.List()[0]
	var notified []string
	lib.onBooksChanged = func(id string) { notified = append(notified, id) }
	ref := SeriesRef{lib.primaryID, "New"}
	var added Book
	for _, content := range []string{"one", "alternative"} {
		notified = nil
		archiveFixture(t, root, "New/1.cbz", content)
		report, err := lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{"New/1.cbz"})
		if err != nil || report.Opened != 1 || len(report.ImageIDs) != 1 || report.Books != 1 || len(report.Errors) > 0 {
			t.Fatal(report, err)
		}
		id := report.ImageIDs[0]
		if len(notified) != 1 || notified[0] != id {
			t.Errorf("notified unrelated books: %q, expected %s", notified, id)
		}
		if len(changes) != 1 {
			t.Fatal("cover change lost")
		}
		pending := <-changes
		if _, ok := pending[id]; !ok || len(pending) != 1 {
			t.Fatal(pending)
		}
		if added.ID != "" && id != added.ID {
			t.Fatal("changed ID on replacement")
		}
		previous := added.documentID
		added, _ = lib.Lookup(id)
		if added.Source != "New/1.cbz" || added.documentID == previous {
			t.Fatal("wrong new book")
		}
		allow := func(string) bool { return true }
		if previous != "" {
			if _, err = lib.DocumentBook(previous, allow); err != sql.ErrNoRows {
				t.Fatal("retained stale document", err)
			}
		}
		if b, err := lib.DocumentBook(added.documentID, allow); err != nil || b.ID != id {
			t.Fatal("missing document", err)
		}
		if oldLookup(ref) || !lib.SeriesLookup()(ref) {
			t.Fatal("series snapshot mutated or missing")
		}
		stats, err := lib.LibraryStats()
		if err != nil || stats[0].Books != 49 || stats[0].Series != 2 || stats[0].Pages != 49 {
			t.Fatal(stats, err)
		}
		if b, ok := lib.Lookup(old.ID); !ok || b.Source != old.Source || b.Added != old.Added {
			t.Fatal("unrelated book changed")
		}
	}
}

func TestScanChangesPreservesWalkOrderAndMixedSeries(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"X/1.cbz", "X-2/1.cbz", "X.cbz", "nested/X/2.cbz"} {
		archiveFixture(t, root, name, name)
	}
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	ref := SeriesRef{lib.primaryID, "X"}
	check := func(name string, groups int, known bool) {
		t.Helper()
		if _, err := lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{name}); err != nil {
			t.Fatal(err)
		}
		stats, err := lib.LibraryStats()
		if err != nil || stats[0].Series != groups || lib.SeriesLookup()(ref) != known {
			t.Fatal(stats, err, lib.SeriesLookup()(ref))
		}
		version := lib.Version()
		if r, err := lib.Refresh(); err != nil || r.Opened != 0 || version != lib.Version() {
			t.Fatal("full scan changed delta snapshot", r, err)
		}
	}
	archiveFixture(t, root, "X/2.cbz", "added")
	check("X/2.cbz", 2, true)
	for i, name := range []string{"X/1.cbz", "X/2.cbz", "nested/X/2.cbz", "X.cbz"} {
		if err := os.Remove(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
		check(name, []int{2, 2, 1, 1}[i], i != 3)
	}
}

func TestScanChangesPreserveUnrelatedLibraryOrder(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	archiveFixture(t, root, "A/first.cbz", "first")
	archiveFixture(t, other, "Other/last.cbz", "last")
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lib.AddLibrary("other", other, false); err != nil {
		t.Fatal(err)
	}
	before := lib.List()
	archiveFixture(t, root, "A/first.cbz", "replace")
	if _, err := lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{"A/first.cbz"}); err != nil {
		t.Fatal(err)
	}
	after := lib.List()
	for i, b := range before {
		if after[i].ID != b.ID {
			t.Fatal("shifted the order of unrelated libraries")
		}
		if current, ok := lib.Lookup(b.ID); !ok || current.Source != b.Source {
			t.Fatal("slot lost")
		}
	}
}

func TestScanChangesDisjointScope(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"A/a.cbz", "C/c.cbz", "E/e.cbz", "G/g.cbz"} {
		archiveFixture(t, root, name, name)
	}
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	var notified []string
	lib.onBooksChanged = func(id string) { notified = append(notified, id) }
	for _, name := range []string{"A/a.cbz", "B/b.cbz", "E/e.cbz", "F/f.cbz"} {
		archiveFixture(t, root, name, name+"-new")
	}
	report, err := lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{"F", "B/b.cbz", "A", "E/e.cbz"})
	if err != nil || report.Opened != 4 || report.Books != 4 {
		t.Fatal(report, err)
	}
	if len(notified) != 4 {
		t.Fatalf("want only 4 dirty IDs, got %q", notified)
	}
	for _, id := range notified {
		b, ok := lib.Lookup(id)
		if !ok || b.Series == "C" || b.Series == "G" {
			t.Fatal("unexpected notification", id)
		}
	}
	before := lib.Version()
	if r, err := lib.Refresh(); err != nil || r.Opened != 0 || r.Books != 6 || before != lib.Version() {
		t.Fatal(r, err)
	}
}

func TestFullScanCommitsOnlyDifferencesAcrossLibraries(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	for _, path := range []string{"A/1.cbz", "B/2.cbz", "C/3.cbz"} {
		archiveFixture(t, a, path, path)
		archiveFixture(t, b, path, path)
	}
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(a, db)
	if err != nil {
		t.Fatal(err)
	}
	other, err := lib.AddLibrary("other", b, false)
	if err != nil {
		t.Fatal(err)
	}
	replaced := lib.List()[0]
	var dirty []string
	lib.onBooksChanged = func(id string) { dirty = append(dirty, id) }
	archiveFixture(t, a, replaced.Source, "changed")
	archiveFixture(t, b, "B/4.cbz", "new")
	report, err := lib.Refresh()
	if err != nil || report.Books != 7 || report.Opened != 2 || len(report.Errors) > 0 {
		t.Fatal(report, err)
	}
	if len(dirty) != 2 {
		t.Fatalf("full scan invalidated unrelated volumes: %q", dirty)
	}
	for _, id := range dirty {
		book, ok := lib.Lookup(id)
		if !ok || (book.ID != replaced.ID && (book.LibraryID != other.ID || book.Source != "B/4.cbz")) {
			t.Fatal("unrelated volume", id)
		}
	}
	version := lib.Version()
	if r, err := lib.Refresh(); err != nil || r.Books != 7 || r.Opened != 0 || len(dirty) != 2 || lib.Version() != version {
		t.Fatal(r, err, dirty)
	}
}

func TestEmptyWarmScanAvoidsWriteTransaction(t *testing.T) {
	root := t.TempDir()
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	tx := 0
	observeScanSQL(t, db, func(op int, action, _ string) {
		if op == sqlite3.SQLITE_TRANSACTION && action == "BEGIN" {
			tx++
		}
	})
	if report, err := lib.Refresh(); err != nil || report.Books != 0 || tx != 0 {
		t.Fatalf("empty warm scan: %+v err=%v tx=%d", report, err, tx)
	}
	if r, err := lib.ScanLibraryWithProgress(context.Background(), "", false, func(scan.Progress) {}); err != nil || r.Books != 0 || tx != 0 {
		t.Fatal(r, err, tx)
	}
	fixture(t, root, "first.cbz")
	if report, err := lib.Refresh(); err != nil || report.Opened != 1 || report.Books != 1 || len(lib.List()) != 1 {
		t.Fatal(report, err)
	}
}
