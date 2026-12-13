package catalog

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOfflineVolumesRequiresMissingFileAndAvailableRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "library")
	fixture(t, root, "Moon/01.cbz")
	fixture(t, root, "Moon/02.cbz")
	store, err := OpenTags(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "Moon", "01.cbz")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.ScanLibrary(lib.primaryID, false); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if n, err := lib.PreviewOfflineVolumes(ctx, lib.primaryID); err != nil || n.Count != 1 {
		t.Fatalf("offline count %+v: %v", n, err)
	}
	preview, err := lib.PreviewOfflineVolumes(ctx, lib.primaryID)
	if err != nil {
		t.Fatal(err)
	}
	fixture(t, root, "Moon/01.cbz")
	second := filepath.Join(root, "Moon", "02.cbz")
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.ScanLibrary(lib.primaryID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.ClearOfflineVolumes(ctx, lib.primaryID, preview.Revision); !errors.Is(err, ErrOfflineCandidatesChanged) {
		t.Fatalf("stale preview: %v", err)
	}
	fixture(t, root, "Moon/02.cbz")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.ScanLibrary(lib.primaryID, false); err != nil {
		t.Fatal(err)
	}
	preview, err = lib.PreviewOfflineVolumes(ctx, lib.primaryID)
	if err != nil {
		t.Fatal(err)
	}

	rollback := errors.New("cleanup failed")
	if _, err := lib.ClearOfflineVolumes(ctx, lib.primaryID, preview.Revision, func(*sql.Tx, string) error { return rollback }); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if n, err := lib.PreviewOfflineVolumes(ctx, lib.primaryID); err != nil || n.Count != 1 {
		t.Fatalf("rollback count %+v: %v", n, err)
	}
	if _, err := lib.ClearOfflineVolumes(ctx, lib.primaryID, "stale"); !errors.Is(err, ErrOfflineCandidatesChanged) {
		t.Fatal(err)
	}

	fixture(t, root, "Moon/01.cbz")
	if n, err := lib.PreviewOfflineVolumes(ctx, lib.primaryID); err != nil || n.Count != 0 {
		t.Fatalf("restored count %+v: %v", n, err)
	}
	if _, err := lib.ClearOfflineVolumes(ctx, lib.primaryID, preview.Revision); !errors.Is(err, ErrOfflineCandidatesChanged) {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if n, err := lib.ClearOfflineVolumes(ctx, lib.primaryID, preview.Revision); err != nil || n != 1 {
		t.Fatalf("cleared %d: %v", n, err)
	}
	if n, err := lib.PreviewOfflineVolumes(ctx, lib.primaryID); err != nil || n.Count != 0 {
		t.Fatalf("remaining %+v: %v", n, err)
	}

	if err := os.Rename(root, root+"-offline"); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.PreviewOfflineVolumes(ctx, lib.primaryID); err == nil {
		t.Fatal("accepted unavailable root")
	}
}
