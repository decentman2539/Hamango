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
