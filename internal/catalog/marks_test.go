package catalog

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"mangagopher/internal/reader"
)

func TestMarkLifetime(t *testing.T) {
	ctx := context.Background()
	root, other := t.TempDir(), t.TempDir()
	fixture(t, root, "a.cbz")
	fixture(t, other, "b.cbz")
	store, err := OpenTags(filepath.Join(t.TempDir(), "marks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err = reader.New(store.db); err != nil {
		t.Fatal(err)
	}
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	first := lib.List()[0]
	added, err := lib.AddLibrary("other", other, true)
	if err != nil {
		t.Fatal(err)
	}
	scope := []string{first.LibraryID, added.ID}
	var second Book
	for _, b := range lib.List() {
		if b.LibraryID == added.ID {
			second = b
		}
	}
	if err := lib.AddMarks(ctx, 1, scope, "later", []string{first.ID, second.ID}); err != nil {
		t.Fatal(err)
	}
	check := func(id string, marked bool) {
		t.Helper()
		got, err := lib.BookMarks(ctx, 1, id)
		if err != nil || got.Later != marked {
			t.Errorf("mark after catalog change: got %+v, want later=%t, err=%v", got, marked, err)
		}
	}
	scan := func(want int) {
		t.Helper()
		if _, err := lib.ScanLibrary(first.LibraryID, false); err != nil {
			t.Fatal(err)
		}
		items, total, err := (PersonalShelf{Library: lib, User: 1}).Page(ctx, scope, "later", "", CollectionFilter{}, 0, 24)
		if err != nil || total != want || len(items) != want {
			t.Fatalf("online marks: %+v, want %d, err=%v", items, want, err)
		}
	}
	away := filepath.Join(t.TempDir(), "away.cbz")
	if err := os.Rename(first.Path, away); err != nil {
		t.Fatal(err)
	}
	scan(1)
	check(first.ID, true)
	if err := os.Rename(away, first.Path); err != nil {
		t.Fatal(err)
	}
	scan(2)
	if err := os.Remove(first.Path); err != nil {
		t.Fatal(err)
	}
	scan(1)
	preview, err := lib.PreviewOfflineVolumes(ctx, first.LibraryID)
	if err != nil {
		t.Fatal(err)
	}
	fail := func(*sql.Tx, string) error { return sql.ErrTxDone }
	if _, err := lib.ClearOfflineVolumes(ctx, first.LibraryID, preview.Revision, fail); err != sql.ErrTxDone {
		t.Fatal(err)
	}
	check(first.ID, true)
	if n, err := lib.ClearOfflineVolumes(ctx, first.LibraryID, preview.Revision); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	check(first.ID, false)
	check(second.ID, true)
	if err := lib.RemoveLibrary(added.ID); err != nil {
		t.Fatal(err)
	}
	check(second.ID, false)
}
