package catalog

import (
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
	a, b := SeriesRef{1, "Moon"}, SeriesRef{2, "Moon"}
	c := Collection{Name: "Favorites", Series: []SeriesRef{a, b}}
	if err := store.Save(&c); err != nil {
		t.Fatal(err)
	}
	got, err := store.All()
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Series, c.Series) {
		t.Fatalf("%+v %v", got, err)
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
