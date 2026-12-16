package catalog

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileChanges(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "a.cbz")
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	changes := lib.FileChanges()
	next := func() map[string]struct{} {
		select {
		case ids := <-changes:
			return ids
		case <-time.After(time.Second):
			t.Fatal("missing file changes")
		}
		return nil
	}
	original := lib.List()[0]
	if _, ok := next()[original.ID]; !ok {
		t.Fatal("missing startup volume")
	}
	if _, err = lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changes:
		t.Fatal("unchanged scan notified")
	default:
	}
	second := t.TempDir()
	fixture(t, second, "b.cbz")
	if _, err := lib.AddLibrary("other", second, true); err != nil {
		t.Fatal(err)
	}
	fixture(t, root, "c.cbz")
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	ids := next()
	if _, ok := ids[original.ID]; ok || len(ids) != 2 {
		t.Fatalf("expected only two new volumes, got %v", ids)
	}
	fixture(t, root, "a.cbz")
	stamp := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(original.Path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if _, err = lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	if _, ok := next()[original.ID]; !ok {
		t.Fatal("missed changed file")
	}

	for range 2 {
		if err := lib.QueueCoverWarm(original.LibraryID); err != nil {
			t.Fatal(err)
		}
	}
	if pending := next(); len(pending) != 2 {
		t.Fatal("duplicate or unscoped manual request", pending)
	}
	if err := lib.QueueCoverWarm("unknown"); err == nil {
		t.Fatal("queued unknown library")
	}
}
