package catalog

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mattn/go-sqlite3"
	"hamango/internal/reader"
)

func TestLibraryIDRetriesInvalidAndTakenCandidates(t *testing.T) {
	var stream bytes.Buffer
	for _, id := range []string{"11111111", "ZZZZZZZZ", "A1234567", "B1234567"} {
		data, err := libraryAlphabet.DecodeString(id)
		if err != nil {
			t.Fatal(err)
		}
		stream.Write(data)
	}
	id, err := newLibraryID(&stream, []Source{{ID: "A1234567"}})
	if err != nil || id != "B1234567" {
		t.Fatal(id, err)
	}
	if _, err := newLibraryID(&stream, nil); err == nil {
		t.Fatal("ignored entropy source error")
	}
}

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
	second, err := lib.AddLibrary("new", t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	name := "renamed"
	if renamed, err := lib.UpdateLibrary(second.ID, LibraryPatch{Name: &name}); err != nil || renamed.ID != second.ID || renamed.Primary {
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
	format := regexp.MustCompile("^[0-9A-Z]{8}$")
	for _, source := range sources {
		if !format.MatchString(source.ID) || !strings.ContainsAny(source.ID, "0123456789") || !strings.ContainsAny(source.ID, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			t.Fatalf("invalid ID: %q", source.ID)
		}
	}
}

func TestLibraryIDConstraints(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(librarySchema); err != nil {
		t.Fatal(err)
	}
	for id, valid := range map[string]bool{
		"0ABCXYZ9": true, "A1234567": true, "A123456": false, "A12345678": false,
		"A123456789012": false, "12345678": false, "ABCDEFGH": false,
		"A123456i": false, "A123456I": false, "A123456/": false,
	} {
		_, err := db.Exec("INSERT INTO library_roots(id,name,path) VALUES(?,?,?)", id, id, id)
		if ValidLibraryID(id) != valid || (err == nil) != valid {
			t.Errorf("ID %q: valid=%v, insert=%v", id, ValidLibraryID(id), err)
		}
	}
}

func TestLibraryIDRequiresOfflineMigration(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE library_roots(id TEXT PRIMARY KEY, path TEXT, is_primary INTEGER);
 INSERT INTO library_roots VALUES('A123456789012','/old',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := openPrimaryLibrary(db, "/new"); err == nil || !strings.Contains(err.Error(), "migrate_library_ids.py") {
		t.Fatalf("expected offline migration error, got %v", err)
	}
	var path string
	if err := db.QueryRow("SELECT path FROM library_roots").Scan(&path); err != nil || path != "/old" {
		t.Fatal(path, err)
	}
}

func downgradeShelfKind(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`DROP VIEW series_members;
 DROP VIEW IF EXISTS loose_books;
 DROP TRIGGER tag_filter_loose;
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

func TestShelfTotalsScopeAndFilters(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "shelf.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.db.Exec(shelfSchema+`
 INSERT INTO shelf(id,library_id,series,title,search,pages,modified,loose) VALUES
 ('a',?,'Alpha','Alpha','alpha',1,'',1),('b',?,'Beta','Beta','beta',1,'',1),('c',?,'Alpha','Alpha','alpha',1,'',1);
 INSERT INTO book_tags VALUES('a','rare'),('c','rare');`, testLibrary, testLibrary, testOtherLibrary); err != nil {
		t.Fatal(err)
	}
	progress, err := reader.New(store.db)
	if err != nil {
		t.Fatal(err)
	}
	if err := progress.Save(5, "a", 1); err != nil {
		t.Fatal(err)
	}
	// Beyond the last page only the total is needed. No volume index should be scanned.
	reads := 0
	observeScanSQL(t, store.db, func(op int, table, _ string) {
		if op == sqlite3.SQLITE_READ && table == "shelf" {
			reads++
		}
	})
	check := func(q ShelfFilter, want int) {
		t.Helper()
		q.Limit, q.Offset = 1, 10
		page, err := store.Shelf(context.Background(), q)
		if err != nil || page.Total != want || len(page.Items) != 0 {
			t.Fatalf("%+v: %+v, %v", q, page, err)
		}
	}
	one := []string{testLibrary}
	check(ShelfFilter{}, 0)
	check(ShelfFilter{Libraries: one}, 2)
	check(ShelfFilter{Libraries: []string{testLibrary, testOtherLibrary, testLibrary}}, 3)
	check(ShelfFilter{Libraries: one, Sort: "read-desc", UserID: 5}, 2)
	if reads != 0 {
		t.Errorf("unfiltered totals read the volume table %d times", reads)
	}
	check(ShelfFilter{Libraries: one, Tags: []string{"rare"}}, 1)
	check(ShelfFilter{Libraries: one, Search: "alpha"}, 1)
	check(ShelfFilter{Libraries: one, Initial: "#"}, 0)
	check(ShelfFilter{Libraries: one, States: []string{"read"}, UserID: 5}, 1)
	check(ShelfFilter{Libraries: one, PageImagesOnly: true}, 2)
	if reads == 0 {
		t.Error("filtered totals did not consult the volume table")
	}
}

func TestShelfTotalsBackfillAndWrites(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "shelf.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	db := store.db
	if _, err := db.Exec(`CREATE TABLE shelf (
 id TEXT PRIMARY KEY, library_id TEXT NOT NULL, series TEXT NOT NULL, title TEXT NOT NULL,
 search TEXT NOT NULL, pages INTEGER NOT NULL, modified TEXT NOT NULL, volume_key TEXT,
 writer_key TEXT, release_date TEXT, loose INTEGER NOT NULL) WITHOUT ROWID;
 INSERT INTO shelf VALUES ('a',?,'A','A','a',1,'',NULL,'','',1), ('b',?,'B','B','b',1,'',NULL,'','',1)`,
		testLibrary, testOtherLibrary); err != nil {
		t.Fatal(err)
	}
	check := func(a, b int) {
		t.Helper()
		for id, want := range map[string]int{testLibrary: a, testOtherLibrary: b} {
			page, err := store.Shelf(context.Background(), ShelfFilter{Libraries: []string{id}, Limit: 10})
			if err != nil || page.Total != want || len(page.Items) != want {
				t.Fatalf("%s: got %+v, want %d, %v", id, page, want, err)
			}
		}
	}
	for range 2 {
		if err := initializeShelf(db); err != nil {
			t.Fatal(err)
		}
		check(1, 1)
	}
	write := func(library string, commit bool) {
		t.Helper()
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		book := Book{ID: "a", LibraryID: library, Source: "a.cbz"}
		book.Title = "Edited"
		if err := indexBook(tx, book); err != nil {
			t.Fatal(err)
		}
		if commit {
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(testLibrary, true)
	check(1, 1)
	write(testOtherLibrary, false)
	check(1, 1)
	write(testOtherLibrary, true)
	check(0, 2)
	if _, err := db.Exec("DELETE FROM shelf WHERE library_id=?", testOtherLibrary); err != nil {
		t.Fatal(err)
	}
	check(0, 0)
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
		if err = writer.queueBook(tx, book); err != nil {
			b.Fatal(err)
		}
		if _, err = tx.Exec("INSERT INTO volume_identity(id,library_id,source,digest) VALUES(?,?,?,'')", id, book.LibraryID, book.Source); err != nil {
			b.Fatal(err)
		}
	}
	if err = writer.flush(tx); err != nil {
		b.Fatal(err)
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
