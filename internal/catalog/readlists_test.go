package catalog

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

func TestReadListOrderAndStaleEdit(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lists, err := NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	original := ReadList{Name: "Tour", Books: []string{"moon", "fern"}}
	if err = lists.Save(&original); err != nil {
		t.Fatal(err)
	}
	edited := original
	edited.Books = []string{"fern", "moon"}
	if err = lists.Save(&edited); err != nil {
		t.Fatal(err)
	}
	if err = lists.Save(&original); !errors.Is(err, ErrStaleList) {
		t.Fatalf("stale edit: %v", err)
	}
	all, err := lists.All()
	if err != nil || len(all) != 1 || !slices.Equal(all[0].Books, edited.Books) {
		t.Fatalf("after reorder: %v %v", all, err)
	}
}

func TestCollectionsKeepSameNamedSeriesInDifferentLibraries(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := NewCollections(db)
	if err != nil {
		t.Fatal(err)
	}
	a, b := SeriesRef{testLibrary, "Moon"}, SeriesRef{testOtherLibrary, "Moon"}
	c := Collection{Name: "Favorites", Series: []SeriesRef{a, b}}
	if err := store.Save(&c); err != nil {
		t.Fatal(err)
	}
	got, err := store.Matching(0)
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Series, c.Series) {
		t.Fatalf("%+v %v", got, err)
	}
	other := Collection{Name: "Other", Series: []SeriesRef{a}}
	if err := store.Save(&other); err != nil {
		t.Fatal(err)
	}
	got, err = store.Matching(c.ID)
	if err != nil || len(got) != 1 || got[0].ID != c.ID {
		t.Fatalf("targeted lookup: %+v %v", got, err)
	}
	got, err = store.Matching(other.ID + 1)
	if err != nil || len(got) != 0 {
		t.Fatalf("missing collection: %+v %v", got, err)
	}
	c.Series = []SeriesRef{a, a}
	if err := store.Save(&c); !errors.Is(err, ErrInvalidList) {
		t.Fatalf("duplicate: %v", err)
	}
	if err := store.Delete(c.ID, c.Revision+1); !errors.Is(err, ErrStaleList) {
		t.Fatalf("stale delete: %v", err)
	}
	if err := store.Delete(c.ID, c.Revision); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveLibraryFromCollection(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := NewCollections(db)
	if err != nil {
		t.Fatal(err)
	}
	a, b := SeriesRef{testLibrary, "Moon"}, SeriesRef{testOtherLibrary, "Moon"}
	c := Collection{Name: "Favorites", Series: []SeriesRef{a, b}}
	if err := store.Save(&c); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := store.RemoveLibraryMembers(tx, b.LibraryID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got, err := store.Matching(c.ID)
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Series, []SeriesRef{a}) || got[0].Revision != c.Revision+1 {
		t.Fatal(got, err)
	}
}

func TestReadListNavigationSkipsUnavailableMembers(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(shelfSchema); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES ('a','A0000001','Moon','A','a',1,''),('b','B0000002','Moon','B','b',1,''),('c','A0000001','Moon','C','c',1,'')"); err != nil {
		t.Fatal(err)
	}
	lists, err := NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	list := ReadList{Name: "Series", Books: []string{"a", "removed", "b", "c"}}
	if err := lists.Save(&list); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		current, previous, next string
		scope                   []string
	}{
		{"a", "", "c", []string{testLibrary}}, {"a", "", "b", []string{testLibrary, testOtherLibrary}},
		{"c", "a", "", []string{testLibrary}}, {"c", "b", "", []string{testLibrary, testOtherLibrary}},
	} {
		nav, err := lists.Navigation(list.ID, tc.current, tc.scope)
		if err != nil || nav.Previous != tc.previous || nav.Next != tc.next || nav.Name != list.Name {
			t.Fatalf("%+v %v", nav, err)
		}
	}
	if _, err := lists.Navigation(list.ID, "b", []string{testLibrary}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("hidden member: %v", err)
	}
}

func TestMemberChangeChecksRevision(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lists, err := NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	list := ReadList{Name: "Tour", Books: []string{"a", "b"}}
	if err := lists.Save(&list); err != nil {
		t.Fatal(err)
	}
	if err := lists.ChangeMember(list.ID, list.Revision, "b", "up", nil); err != nil {
		t.Fatal(err)
	}
	if err := lists.ChangeMember(list.ID, list.Revision, "a", "remove", nil); !errors.Is(err, ErrStaleList) {
		t.Fatal(err)
	}
	got, err := lists.All()
	if err != nil || !slices.Equal(got[0].Books, []string{"b", "a"}) {
		t.Fatalf("%v %v", got, err)
	}
}

func TestReadListRenameAndDelete(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec("CREATE TABLE readlists(id INTEGER PRIMARY KEY,revision INTEGER NOT NULL,name TEXT NOT NULL,books TEXT NOT NULL); INSERT INTO readlists VALUES(7,2,'Before','[\"b\",\"a\"]')")
	if err != nil {
		t.Fatal(err)
	}
	lists, err := NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	name := " After "
	if err := lists.Settings(7, 2, &name, nil); err != nil {
		t.Fatal(err)
	}
	got, err := lists.All()
	if err != nil || len(got) != 1 || got[0].Name != "After" || got[0].Revision != 3 || got[0].CreatedAt != 0 || got[0].ModifiedAt <= 0 || !slices.Equal(got[0].Books, []string{"b", "a"}) {
		t.Fatalf("%+v %v", got, err)
	}
	if err := lists.Delete(7, 2); !errors.Is(err, ErrStaleList) {
		t.Fatal(err)
	}
	if err := lists.Delete(7, 3); err != nil {
		t.Fatal(err)
	}
	replacement := ReadList{Name: "Replacement"}
	if err := lists.Save(&replacement); err != nil {
		t.Fatal(err)
	}
	if replacement.ID <= 7 {
		t.Fatalf("reused identity %d", replacement.ID)
	}
}

func TestSearchCollectionNamesRespectsSeriesLibrary(t *testing.T) {
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	collections, err := NewCollections(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(shelfSchema + "INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES ('a','A0000001','Moon','Book','book',3,'')"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{testLibrary, testOtherLibrary} {
		if err := collections.Save(&Collection{Name: "Étoile", Series: []SeriesRef{{id, "Moon"}}}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := collections.SearchNames(ctx, "éTOILE", []string{testLibrary}, false, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled collection search: %v", err)
	}
	found, err := collections.rows.SearchNames(context.Background(), "éTOILE", []string{testLibrary}, false, 0)
	if err != nil || len(found) != 1 || found[0].ID != 1 {
		t.Fatal(found, err)
	}
}

func TestAppendBooksKeepsSelectionOrder(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lists, err := NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	initial := ReadList{Name: "Night", Books: []string{"middle"}}
	if err := lists.Save(&initial); err != nil {
		t.Fatal(err)
	}
	added, err := lists.AppendBooks(initial.ID, initial.Revision, []string{"last", "middle", "first", "last"})
	if err != nil || added != 2 {
		t.Fatal(added, err)
	}
	if _, err := lists.AppendBooks(initial.ID, initial.Revision, []string{"stale"}); !errors.Is(err, ErrStaleList) {
		t.Fatal(err)
	}
	all, err := lists.All()
	if err != nil || !slices.Equal(all[0].Books, []string{"middle", "last", "first"}) {
		t.Fatal(all, err)
	}
	added, err = lists.AppendBooks(initial.ID, all[0].Revision, []string{"first"})
	if err != nil || added != 0 {
		t.Fatal(added, err)
	}
	added, err = lists.AppendBooks(initial.ID, all[0].Revision, []string{"new"})
	if err != nil || added != 1 {
		t.Fatal(added, err)
	}
	stored, err := lists.All()
	if err != nil || stored[0].Revision != all[0].Revision+1 || !slices.Equal(stored[0].Books, []string{"middle", "last", "first", "new"}) {
		t.Fatal(stored, err)
	}
}

func TestReadListResumeFollowsPersonalProgressAndVisibleOrder(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(shelfSchema + `CREATE TABLE progress(user_id INTEGER, book_id TEXT,page INTEGER,read_at INTEGER);
	INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES ('a','A0000001','M','A','a',4,''),('b','B0000002','M','B','b',4,''),('c','A0000001','M','C','c',4,'');
	INSERT INTO progress VALUES(7,'b',2,99),(7,'a',2,90);`)
	if err != nil {
		t.Fatal(err)
	}
	lists, err := NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	list := ReadList{Name: "Trail", Books: []string{"missing", "b", "c", "a"}}
	if err := lists.Save(&list); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		user int64
		libs []string
		id   string
		page int
	}{
		{7, []string{testLibrary}, "a", 2}, {8, []string{testLibrary}, "c", 0}, {7, []string{testLibrary, testOtherLibrary}, "b", 2}, {7, nil, "", 0},
	} {
		got, err := lists.Reading(list.ID, tc.user, tc.libs)
		if err != nil || got.BookID != tc.id || got.Page != tc.page {
			t.Fatal(tc, got, err)
		}
	}
}

func TestSummaryLooksUpOneListWithinScope(t *testing.T) {
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lists, err := NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(shelfSchema + "INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES ('a','A0000001','M','A','a',1,''); INSERT INTO readlists(id,name,revision,books) VALUES (1,'target',1,'[\"a\",\"missing\"]'),(2,'other',1,'invalid')"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		admin   bool
		library string
		count   int
	}{{true, testLibrary, 2}, {false, testLibrary, 1}, {false, testOtherLibrary, 0}} {
		rows, err := lists.Summaries(1, tc.admin, []string{tc.library})
		if err != nil {
			t.Fatal(err)
		}
		if tc.count == 0 && len(rows) != 0 || tc.count > 0 && (len(rows) != 1 || rows[0].Count != tc.count || rows[0].ID != 1) {
			t.Fatal(tc, rows)
		}
	}
}

func TestReadListMoveAcrossUnavailableBook(t *testing.T) {
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lists, err := NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	lists = lists.ForUser(1)
	list := ReadList{Name: "Order", Books: []string{"a", "hidden", "b"}}
	if err := lists.Save(&list); err != nil {
		t.Fatal(err)
	}
	if err := lists.ChangeMember(list.ID, list.Revision, "b", "up", func(id string) bool { return id != "hidden" }); err != nil {
		t.Fatal(err)
	}
	got, _, err := lists.Find(list.ID)
	if err != nil || !slices.Equal(got.Books, []string{"b", "hidden", "a"}) {
		t.Fatal(got, err)
	}
}
