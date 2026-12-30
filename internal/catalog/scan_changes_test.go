package catalog

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"hamango/internal/scan"
)

func publishLinkFixture(lib *Library) {
	ids := make(map[string]int, len(lib.books))
	for i := range lib.books {
		b := &lib.books[i]
		b.ID = b.LibraryID + "/" + b.Source
		ids[b.ID] = i
	}
	lib.publishBooks(lib.books, ids, false)
}

func TestLinkedChangesScope(t *testing.T) {
	book := func(library, source, stamp string) Book {
		return Book{LibraryID: library, Source: source, version: scan.File{Stamp: stamp}}
	}
	lib := Library{books: []Book{
		book("main", "outside.cbz", "linked"),
		book("main", "series/a.cbz", "linked"),
		book("main", "series/nested/b.cbz", "linked"),
		book("other", "foreign.cbz", "linked"),
		book("other", "series/one.cbz", "other"),
		book("main", "unrelated.cbz", "other"),
		book("main", "series/no-stamp.cbz", ""),
		book("main", "unknown.cbz", ""),
	}}
	publishLinkFixture(&lib)
	changes := scan.Changes{"series": {}}
	linked, _ := lib.linkedChanges("main", changes, nil)
	if !maps.Equal(linked, scan.Changes{"outside.cbz": {}}) {
		t.Fatalf("unexpected scan expansion: %v", linked)
	}
}

func TestScanChangesRefreshesHardLinks(t *testing.T) {
	root := t.TempDir()
	const first = "series/a.cbz"
	archiveFixture(t, root, first, "before")
	if err := os.Link(filepath.Join(root, first), filepath.Join(root, "b.cbz")); err != nil {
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
	books := lib.List()
	if len(books) != 2 {
		t.Fatal("missing hard link")
	}
	if books[0].version.Stamp == "" {
		t.Skip("file stamps unavailable")
	}
	// Truncate and rewrite the same inode. Directory watchers only report
	// the path used for writing; both catalog entries need the new version.
	archiveFixture(t, root, first, "changed in place")
	if _, err := lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{first}); err != nil {
		t.Fatal(err)
	}
	for _, before := range books {
		after, ok := lib.Lookup(before.ID)
		if !ok || before.FileVersion() == after.FileVersion() {
			t.Errorf("%s retained its old version or lost identity", before.Source)
		} else if _, err := after.CheckedStamp(); err != nil {
			t.Errorf("%s no longer matches its file: %v", after.Source, err)
		}
	}
}

func TestScanChangesNewHardLinkRefreshesOriginal(t *testing.T) {
	root := t.TempDir()
	archiveFixture(t, root, "series/original.cbz", "original")
	archiveFixture(t, root, "unrelated.cbz", "unrelated")
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	var original Book
	for _, b := range lib.List() {
		if b.Source == "series/original.cbz" {
			original = b
		}
	}
	if original.ID == "" {
		t.Fatal("missing original")
	}
	if original.version.Stamp == "" {
		t.Skip("file stamps unavailable")
	}
	if err := os.Remove(filepath.Join(root, "unrelated.cbz")); err != nil {
		t.Fatal(err)
	}
	// The directory watcher only receives CREATE for the new path. The
	// link count change also advances ctime on the existing volume.
	if err := os.Link(original.Path, filepath.Join(root, "new.cbz")); err != nil {
		t.Fatal(err)
	}
	report, err := lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{"new.cbz"})
	if err != nil || report.Directories != 0 || len(lib.List()) != 3 {
		t.Fatalf("unexpected scan scope: %+v, %v", report, err)
	}
	current, ok := lib.Lookup(original.ID)
	if !ok || current.Source != original.Source {
		t.Fatal("original lost identity")
	}
	if _, err := current.CheckedStamp(); err != nil {
		t.Errorf("original is stale after adding a hard link: %v", err)
	}
}

func TestScanChangesIgnoresRecycledInode(t *testing.T) {
	root := t.TempDir()
	archiveFixture(t, root, "new.cbz", "new")
	archiveFixture(t, root, "other.cbz", "unrelated")
	changes := scan.Changes{"new.cbz": {}}
	var lib Library
	files, _, err := lib.Scanner.FilesChanged(root, changes)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	// Simulate an inode reused after deletion without depending on the
	// filesystem's allocation policy. Neither old path points at new.cbz.
	for _, name := range []string{"gone.cbz", "other.cbz"} {
		lib.books = append(lib.books, Book{LibraryID: "main", Source: name, version: files[0]})
	}
	publishLinkFixture(&lib)
	got, _, err := lib.filesChanged(lib.Scanner, Source{ID: "main", Path: root}, changes)
	if err != nil || len(got) != 1 || len(changes) != 1 {
		t.Fatalf("expanded unrelated paths: %+v, %v", changes, err)
	}
}

func TestScanChangesDoesNotWalkUnrelatedBooks(t *testing.T) {
	root := t.TempDir()
	archiveFixture(t, root, "keep.cbz", "unrelated")
	archiveFixture(t, root, "move.cbz", "move")
	archiveFixture(t, root, "sub/removed.cbz", "remove")
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	var moved, keep string
	for _, b := range lib.List() {
		switch b.Source {
		case "keep.cbz":
			keep = b.ID
		case "move.cbz":
			moved = b.ID
		}
	}
	if err := os.Remove(filepath.Join(root, "keep.cbz")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "sub")); err != nil {
		t.Fatal(err)
	}
	archiveFixture(t, root, "new/a.cbz", "new")
	if err := os.Rename(filepath.Join(root, "move.cbz"), filepath.Join(root, "new/moved.cbz")); err != nil {
		t.Fatal(err)
	}
	report, err := lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{"sub", "move.cbz", "new", "new/a.cbz", "new"})
	if err != nil || report.Directories != 1 || report.Opened != 2 || len(lib.List()) != 3 {
		t.Fatalf("bad delta %+v %v", report, err)
	}
	if b, ok := lib.Lookup(moved); !ok || b.Source != "new/moved.cbz" {
		t.Fatal("move lost identity")
	}
	if _, ok := lib.Lookup(keep); !ok {
		t.Fatal("processed unrelated root file")
	}
	archiveFixture(t, root, "root.cbz", "root")
	report, err = lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{"root.cbz"})
	if err != nil || report.Directories != 0 || report.Opened != 1 || len(lib.List()) != 4 {
		t.Fatal(report, err)
	}
	if _, err := lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{"../unsafe"}); err == nil {
		t.Fatal("accepted external path")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "external")); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{"external/test.cbz"}); err == nil {
		t.Fatal("followed symlink")
	}
	if err := os.Rename(root, root+".offline"); err != nil {
		t.Fatal(err)
	}
	defer os.Rename(root+".offline", root)
	if _, err := lib.ScanChanges(context.Background(), lib.primaryID, nil, []string{"keep.cbz"}); err == nil || len(lib.List()) != 4 {
		t.Fatal("unavailable root removed books", err)
	}
}
