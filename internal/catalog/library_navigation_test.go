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

func TestLibraryPublicIdentity(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "libraries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	if _, err = db.Exec("CREATE TABLE library_roots(id INTEGER PRIMARY KEY,name TEXT NOT NULL UNIQUE,path TEXT NOT NULL UNIQUE); INSERT INTO library_roots VALUES(1,'old',?),(2,'second',?)", root, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	lib, err := Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[int64]string{}
	before, err := lib.Sources()
	if err != nil || len(before) != 2 {
		t.Fatal(err)
	}
	for _, source := range before {
		ids[source.ID] = source.PublicID
	}
	third, err := lib.AddLibrary("new", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ids[third.ID] = third.PublicID
	if renamed, err := lib.RenameLibrary(third.ID, "renamed"); err != nil || renamed.PublicID != third.PublicID {
		t.Fatal(renamed, err)
	}
	lib, err = Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := lib.Sources()
	if err != nil || len(sources) != 3 {
		t.Fatal(sources, err)
	}
	seen := map[string]bool{}
	for _, id := range []string{"1", "02", "+3", "999"} {
		if resolved, err := lib.ResolveLibraryID(id); err != sql.ErrNoRows || resolved != 0 {
			t.Errorf("resolved internal key %q as %d, err=%v", id, resolved, err)
		}
	}
	format := regexp.MustCompile("^[0-9A-Z]{13}$")
	for _, source := range sources {
		token := source.PublicID
		if resolved, err := lib.ResolveLibraryID(token); err != nil || resolved != source.ID {
			t.Fatal(resolved, err)
		}
		if !format.MatchString(token) || !strings.ContainsAny(token, "0123456789") || !strings.ContainsAny(token, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") || seen[token] || ids[source.ID] != token {
			t.Fatalf("unstable ID: %q", token)
		}
		seen[token] = true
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
	q := ShelfFilter{Libraries: []int64{1}, Mixed: true, Limit: 2, Offset: 1}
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
		book := Book{ID: id, LibraryID: 1, Series: id, Source: id + ".cbz"}
		if i >= 50000 {
			book.LibraryID = 2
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
		lib   int64
		total int
	}{{"standalone", 1, 50000}, {"series", 2, 2}} {
		b.Run(sample.name, func(b *testing.B) {
			q := ShelfFilter{Libraries: []int64{sample.lib}, Mixed: true, Limit: 24}
			for i := 0; i < b.N; i++ {
				page, err := store.FilteredSeriesPage(context.Background(), q)
				if err != nil || page.Total != sample.total || len(page.Items) != min(24, sample.total) {
					b.Fatal(page.Total, err)
				}
			}
		})
	}
}
