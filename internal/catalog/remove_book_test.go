package catalog

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRemovalPreviewIncludesWholeDirectoryOnly(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"Moon.cbz", "Moon/01.cbz", "Moon/02.cbz", "Other.cbz"} {
		fixture(t, root, name)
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
	ctx := context.Background()
	selection := RemovalSelection{Series: []SeriesRef{{lib.primaryID, "Moon"}}}
	preview, err := lib.PreviewRemoval(selection)
	if err != nil || preview.Count != 2 {
		t.Fatal(preview, err)
	}
	fixture(t, root, "Moon/03.cbz")
	if _, err = lib.DeepScanLibrary(context.Background(), lib.primaryID); err != nil {
		t.Fatal(err)
	}
	if _, err = lib.RemoveBooks(ctx, selection, preview.Revision); !errors.Is(err, ErrRemovalChanged) || len(lib.List()) != 5 {
		t.Fatal("stale preview", err)
	}
	preview, err = lib.PreviewRemoval(selection)
	if err != nil || preview.Count != 3 {
		t.Fatal(preview, err)
	}
	if _, err = db.Exec("CREATE TRIGGER refuse BEFORE DELETE ON shelf BEGIN SELECT RAISE(ABORT, 'rollback'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = lib.RemoveBooks(ctx, selection, preview.Revision); err == nil {
		t.Fatal("expected failure")
	}
	if removed, err := lib.RemovedBooks(ctx, lib.primaryID); err != nil || len(removed) != 0 || len(lib.List()) != 5 {
		t.Fatal("partial removal", removed, err)
	}
	if _, err = db.Exec("DROP TRIGGER refuse"); err != nil {
		t.Fatal(err)
	}
	if n, err := lib.RemoveBooks(ctx, selection, preview.Revision); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	if _, err = lib.DeepScanLibrary(context.Background(), lib.primaryID); err != nil {
		t.Fatal(err)
	}
	if len(lib.List()) != 2 {
		t.Fatal("rescan reinstated removed volumes")
	}
	for _, book := range lib.List() {
		if !book.isLoose() {
			t.Fatal("wrong target", book.Source)
		}
	}
}

func TestRemovedVolumeIsReservedUntilRestored(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "001.cbz")
	metadataBook(t, file, "Embedded", "Writer")
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	original := lib.List()[0]
	id := original.ID
	version := lib.Version()
	name := "  星海  "
	edited, err := lib.PatchMetadata(id, map[string]*string{"title": &name})
	if err != nil || edited.Title != "星海" {
		t.Fatalf("display name: %q, %v", edited.Title, err)
	}
	if lib.Version() == version {
		t.Fatal("renaming a book must invalidate other clients' shelf caches")
	}
	if err := lib.RemoveBook(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if _, ok := lib.Lookup(id); ok {
		t.Fatal("book still visible")
	}
	// A copy must not inherit progress or overrides from the removed path.
	copyPath := filepath.Join(root, "copy.cbz")
	if err := os.Link(file, copyPath); err != nil {
		t.Fatal(err)
	}
	lib, err = Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lib.DeepScanLibrary(context.Background(), original.LibraryID); err != nil {
		t.Fatal(err)
	}
	if books := lib.List(); len(books) != 1 || books[0].ID == id || books[0].Title != "Embedded" {
		t.Fatalf("copied book: %+v", books)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err = lib.RestoreBook(context.Background(), id); err == nil {
		t.Fatal("restored missing file")
	}
	preview, err := lib.PreviewOfflineVolumes(context.Background(), original.LibraryID)
	if err != nil || preview.Count != 0 {
		t.Fatalf("removed book eligible for cleanup: %+v %v", preview, err)
	}
	if err := os.Link(copyPath, file); err != nil {
		t.Fatal(err)
	}
	restored, err := lib.RestoreBook(context.Background(), id)
	if err != nil || restored.ID != id || restored.Title != "星海" || restored.Added != original.Added || len(lib.List()) != 2 {
		t.Fatalf("restore: %+v %v", restored, err)
	}
	empty := " "
	restored, err = lib.PatchMetadata(id, map[string]*string{"title": &empty})
	if err != nil || restored.Title != "001" || restored.Source != "001.cbz" {
		t.Fatalf("filename: %+v %v", restored, err)
	}
	lib, err = Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if b, ok := lib.Lookup(id); !ok || b.Title != "001" {
		t.Fatalf("restart: %+v", b)
	}
	restored, err = lib.PatchMetadata(id, map[string]*string{"title": nil})
	if err != nil || restored.Title != "Embedded" {
		t.Fatalf("reset: %+v %v", restored, err)
	}
}
