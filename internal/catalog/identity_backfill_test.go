package catalog

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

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
	if err = upgraded.saveBackfilledDigest(context.Background(), missing, books[0].digest); err == nil {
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
