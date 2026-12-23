package catalog

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hamango/internal/scan"
)

func TestBulkStartupBackfillsDocumentAndDigest(t *testing.T) {
	root := t.TempDir()
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fixture(t, root, "known.cbz")
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	known := lib.List()[0]
	fixture(t, root, "new.cbz")
	data, err := os.ReadFile(known.Path)
	if err != nil {
		t.Fatal(err)
	}
	// A ZIP with a prefix is still readable. Keep the test data sparse.
	for i := range 16 {
		f, err := os.Create(filepath.Join(root, fmt.Sprintf("%02d.cbz", i)))
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteAt(data, 4<<20)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	startup := func() *Library {
		l, err := Open(root, db)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		report, err := l.ScanLibraryWithProgress("", false, func(scan.Progress) {})
		if err != nil || report.Books != 18 {
			t.Fatal(report, err)
		}
		t.Log("publish", time.Since(start))
		return l
	}
	lib = startup()
	for _, b := range lib.List() {
		if b.ID != known.ID && (b.digest != "" || b.documentID != "" || b.Pages != 1) {
			t.Fatal("new volumes should be readable before hashing")
		}
	}
	lib = startup()
	for _, b := range lib.List() {
		if b.ID != known.ID && b.digest != "" {
			t.Fatal("pending volumes hashed before backfill")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := lib.BackfillDigests(ctx); err != context.Canceled {
		t.Fatal(err)
	}
	if err := lib.BackfillDigests(context.Background()); err != nil {
		t.Fatal(err)
	}
	check := func(l *Library) {
		t.Helper()
		if _, err := l.DocumentBook(known.documentID, func(string) bool { return true }); err != ErrAmbiguousDocument {
			t.Fatalf("document lookup did not include copy: %v", err)
		}
		for _, b := range l.List() {
			if b.digest == "" {
				t.Fatal("missing digest after backfill")
			}
		}
		if b, ok := l.Lookup(known.ID); !ok || b.Source != known.Source {
			t.Fatal("old ID changed")
		}
	}
	check(lib)
	reopened, err := Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	check(reopened)
}

func TestLegacyDigestBackfillResumesAfterRestart(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "One.cbz")
	fixture(t, root, "Two.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	original, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	books := original.List()
	if _, err = db.Exec("DELETE FROM volume_identity WHERE id=?", books[0].ID); err != nil {
		t.Fatal(err)
	}
	upgraded, report, err := LoadWithReport(root, db)
	if err != nil || report.Opened != 0 {
		t.Fatalf("startup: %+v, %v", report, err)
	}
	missing, ok := upgraded.Lookup(books[0].ID)
	if !ok || missing.digest != "" || missing.Pages == 0 {
		t.Fatal("cached volume unavailable or already hashed")
	}
	// Replacing the file after hashing must not attach the old digest.
	data, err := os.ReadFile(missing.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(missing.Path, append(data, 0), 0600); err != nil {
		t.Fatal(err)
	}
	if err = upgraded.saveBackfilledDigest(context.Background(), missing, archiveIDs{books[0].digest, books[0].documentID}); err == nil {
		t.Fatal("accepted stale digest")
	}
	// Restore the content and refresh to register its new file version.
	if err = os.WriteFile(missing.Path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = upgraded.Refresh(); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("DELETE FROM volume_identity WHERE id=?", missing.ID); err != nil {
		t.Fatal(err)
	}
	upgraded, _, err = LoadWithReport(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if err := upgraded.BackfillDigests(context.Background()); err != nil {
		t.Fatal(err)
	}
	reopened, report, err := LoadWithReport(root, db)
	if err != nil || report.Opened != 0 {
		t.Fatal(report, err)
	}
	for _, b := range books {
		restored, ok := reopened.Lookup(b.ID)
		if !ok || restored.digest != b.digest {
			t.Fatal("lost digest", b.ID)
		}
	}
}

func TestKnownMoveOntoVolumeAwaitingDigest(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "Known.cbz")
	fixture(t, root, "Pending.cbz")
	pendingPath := filepath.Join(root, "Pending.cbz")
	// ZIP permits trailing bytes. Distinguish the two archives' full contents.
	file, err := os.OpenFile(pendingPath, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.WriteString("pending"); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	known, pending := lib.List()[0], lib.List()[1]
	if _, err = db.Exec("DELETE FROM volume_identity WHERE id=?", pending.ID); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(known.Path, pending.Path); err != nil {
		t.Fatal(err)
	}
	lib, err = Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	moved, ok := lib.Lookup(known.ID)
	if !ok || moved.Source != pending.Source || moved.digest != known.digest {
		t.Fatal("known content lost its ID during upgrade")
	}
	if _, ok := lib.Lookup(pending.ID); ok {
		t.Fatal("displaced volume still online")
	}
}
