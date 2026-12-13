package catalog

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestLibraryIdentity(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "libraries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	lib, err := Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	var valid bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('library_roots') WHERE name='id' AND type='TEXT' AND pk=1)
 AND NOT EXISTS(SELECT 1 FROM pragma_table_info('library_roots') WHERE name='public_id')
 AND NOT EXISTS(SELECT 1 FROM sqlite_master WHERE name='library_id_sequence')`).Scan(&valid); err != nil || !valid {
		t.Fatal("expected a single text primary key", err)
	}
	sources, err := lib.Sources()
	if err != nil || len(sources) != 1 || !sources[0].Primary {
		t.Fatal(sources, err)
	}
	first := sources[0].ID
	second, err := lib.AddLibrary("new", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if renamed, err := lib.RenameLibrary(second.ID, "renamed"); err != nil || renamed.ID != second.ID || renamed.Primary {
		t.Fatal(renamed, err)
	}
	lib, err = Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	sources, err = lib.Sources()
	if err != nil || len(sources) != 2 || sources[0].ID != first || sources[1].ID != second.ID || first == second.ID {
		t.Fatal(sources, err)
	}
	format := regexp.MustCompile("^[0-9A-Z]{13}$")
	for _, source := range sources {
		if !format.MatchString(source.ID) || !strings.ContainsAny(source.ID, "0123456789") || !strings.ContainsAny(source.ID, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			t.Fatalf("invalid ID: %q", source.ID)
		}
	}
}

func downgradeShelfKind(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`DROP VIEW series_members;
 DROP VIEW IF EXISTS loose_books;
 DROP INDEX shelf_by_kind;
 ALTER TABLE shelf DROP COLUMN loose;
 CREATE VIEW loose_books AS SELECT id FROM volume_identity WHERE source<>'' AND instr(source,'/')=0;
 CREATE VIEW series_members AS SELECT * FROM shelf;`); err != nil {
		t.Fatal(err)
	}
}

func TestMixedStandalonePage(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.cbz", "b.cbz", "c.cbz"} {
		fixture(t, root, name)
	}
	store, err := OpenTags(filepath.Join(t.TempDir(), "books.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.Exec("UPDATE shelf SET title='A' WHERE title='c'"); err != nil {
		t.Fatal(err)
	}
	q := ShelfFilter{Libraries: []string{lib.primaryID}, Mixed: true, Limit: 2, Offset: 1}
	page, err := store.FilteredSeriesPage(context.Background(), q)
	if err != nil || page.BookTotal != 3 || page.SeriesTotal != 0 || len(page.Items) != 2 || page.Items[0].Title != "a" || page.Items[1].Title != "b" || page.Items[0].CoverID != page.Items[0].BookID || page.Items[0].Volumes != 1 {
		t.Fatal(page, err)
	}
	q.Offset = 10
	page, err = store.FilteredSeriesPage(context.Background(), q)
	if err != nil || page.Total != 3 || len(page.Items) != 0 {
		t.Fatal(page, err)
	}
	fixture(t, root, "A/1.cbz")
	if _, err = lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	downgradeShelfKind(t, store.db)
	if _, err = Open(root, store.db); err != nil {
		t.Fatal(err)
	}
	q.Offset = 0
	page, err = store.FilteredSeriesPage(context.Background(), q)
	if err != nil || page.SeriesTotal != 1 || page.BookTotal != 3 || page.Items[0].BookID != "" {
		t.Fatal(page, err)
	}
}

func BenchmarkLibraryNavigation(b *testing.B) {
	store, err := OpenTags(filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	if _, err = store.db.Exec(shelfSchema); err != nil {
		b.Fatal(err)
	}
	tx, err := store.db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	defer tx.Rollback()
	writer := newBookIndexWriter()
	for i := 0; i < 50064; i++ {
		id := fmt.Sprintf("%064x", i)
		book := Book{ID: id, LibraryID: testLibrary, Series: id, Source: id + ".cbz"}
		if i >= 50000 {
			book.LibraryID = testOtherLibrary
			book.Series = fmt.Sprintf("S%d", i%2)
			book.Source = book.Series + "/" + id + ".cbz"
		}
		book.Title = id
		if err = writer.indexBook(tx, book); err != nil {
			b.Fatal(err)
		}
		if _, err = tx.Exec("INSERT INTO volume_identity VALUES(?,?,?,'')", id, book.LibraryID, book.Source); err != nil {
			b.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		b.Fatal(err)
	}
	for _, sample := range []struct {
		name  string
		lib   string
		total int
	}{{"standalone", testLibrary, 50000}, {"series", testOtherLibrary, 2}} {
		b.Run(sample.name, func(b *testing.B) {
			q := ShelfFilter{Libraries: []string{sample.lib}, Mixed: true, Limit: 24}
			for i := 0; i < b.N; i++ {
				page, err := store.FilteredSeriesPage(context.Background(), q)
				if err != nil || page.Total != sample.total || len(page.Items) != min(24, sample.total) {
					b.Fatal(page.Total, err)
				}
			}
		})
	}
}
