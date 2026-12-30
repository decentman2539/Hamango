package catalog

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"hamango/internal/scan"
)

func TestFreshLibraryStreamsBeforeLastDirectory(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	fixture(t, root, "original.cbz")
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	original := lib.List()[0]
	source, err := lib.AddLibrary("new", other, false)
	if err != nil {
		t.Fatal(err)
	}
	archiveFixture(t, other, "a/1.cbz", "first")
	for i := range 70 {
		archiveFixture(t, other, fmt.Sprintf("z/%02d.cbz", i), "next")
	}
	var first string
	r, err := lib.ScanLibraryWithProgress(context.Background(), source.ID, false, func(p scan.Progress) {
		if p.Published != 1 || first != "" {
			return
		}
		if p.Discovered >= 71 || p.Discovered < 1 {
			t.Fatalf("first book waited for full tree: %+v", p)
		}
		if err := db.QueryRow("SELECT id FROM shelf WHERE library_id=?", source.ID).Scan(&first); err != nil {
			t.Fatal(err)
		}
		if b, ok := lib.Lookup(first); !ok || b.Source != "a/1.cbz" {
			t.Fatal(b, ok)
		}
		archiveFixture(t, other, "z/71.cbz", "last")
	})
	if err != nil || first == "" || r.Books != 72 || r.Opened != 72 {
		t.Fatalf("no early publication: %q %+v %v", first, r, err)
	}
	if b, ok := lib.Lookup(original.ID); !ok || b.Source != original.Source || len(lib.List()) != 73 {
		t.Fatal("sibling changed")
	}
	again, err := lib.ScanLibrary(source.ID, false)
	if err != nil || again.Opened != 0 || again.Books != 72 {
		t.Fatal(again, err)
	}
}

func TestBackgroundReadIncludesScanAndReanalysis(t *testing.T) {
	root := t.TempDir()
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	fixture(t, root, "known.cbz")
	busy, reads := 0, 0
	lib.AcquireBackgroundRead = func(context.Context) (func(), error) {
		busy++
		reads++
		if busy != 1 {
			t.Fatal("nested acquisition")
		}
		return func() { busy-- }, nil
	}
	for i, run := range []func() (scan.Report, error){lib.Refresh, func() (scan.Report, error) { return lib.AnalyzeLibrary(context.Background(), lib.primaryID) }, func() (scan.Report, error) { return lib.RefreshLibraryMetadata(context.Background(), lib.primaryID) }} {
		before := reads
		r, err := run()
		if err != nil || r.Opened != 1 || busy != 0 || reads <= before {
			t.Fatalf("op %d: reads %d busy %d, %+v %v", i, reads, busy, r, err)
		}
	}
	before := reads
	if r, err := lib.Refresh(); err != nil || r.Opened != 0 || reads != before {
		t.Fatal(r, err, reads)
	}
	if err := os.WriteFile(filepath.Join(root, "bad.cbz"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if r, err := lib.Refresh(); err != nil || len(r.Errors) != 1 || busy != 0 || reads <= before {
		t.Fatal(r, err, reads, busy)
	}
}
