package catalog

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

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
	if _, err = lib.DeepScanLibrary(original.LibraryID); err != nil {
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
