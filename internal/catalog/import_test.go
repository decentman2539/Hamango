package catalog

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestImportVolume(t *testing.T) {
	root := t.TempDir()
	samples := t.TempDir()
	fixture(t, samples, "sample.cbz")
	data, err := os.ReadFile(filepath.Join(samples, "sample.cbz"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := lib.ImportVolume(ctx, lib.primaryID, "sample.cbz", bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if len(lib.List()) != 1 {
		t.Fatal(lib.List())
	}
	if _, err := lib.ImportVolume(ctx, lib.primaryID, "sample.cbz", bytes.NewReader(data)); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if _, err := lib.ImportVolume(ctx, lib.primaryID, "broken.cbz", bytes.NewReader([]byte("bad"))); !errors.Is(err, ErrInvalidImport) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "broken.cbz")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestImportIntoSeries(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "nested/Moon/01.cbz")
	data, err := os.ReadFile(filepath.Join(root, "nested/Moon/01.cbz"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	fixture(t, other, "Moon/01.cbz")
	if _, err := lib.AddLibrary("Other", other, true); err != nil {
		t.Fatal(err)
	}
	book, err := lib.ImportSeriesVolume(context.Background(), SeriesRef{lib.primaryID, "Moon"}, "02.cbz", bytes.NewReader(data))
	if err != nil || book.LibraryID != lib.primaryID || book.Series != "Moon" || book.Path != filepath.Join(root, "nested/Moon/02.cbz") {
		t.Fatal(book, err)
	}
}

func TestScanWhileUploadIsWaiting(t *testing.T) {
	root := t.TempDir()
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	reader, writer := io.Pipe()
	defer writer.Close()
	done := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		_, err := lib.ImportVolume(context.Background(), lib.primaryID, "sample.cbz", notifyImportRead{reader, started})
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("upload not started")
	}
	scanned := make(chan error, 1)
	go func() { _, err := lib.ScanLibrary(lib.primaryID, false); scanned <- err }()
	select {
	case err := <-scanned:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("scan blocked by upload")
	}
	if len(lib.List()) != 0 {
		t.Fatal("temporary upload appeared in catalog")
	}
	writer.Close()
	if err := <-done; !errors.Is(err, ErrInvalidImport) {
		t.Fatal(err)
	}
}

type notifyImportRead struct {
	io.Reader
	started chan struct{}
}

func (r notifyImportRead) Read(p []byte) (int, error) {
	select {
	case <-r.started:
	default:
		close(r.started)
	}
	return r.Reader.Read(p)
}

func TestMoveServerVolumeRollsBackFailedIndexWrite(t *testing.T) {
	t.Run("same filesystem", func(t *testing.T) { checkMoveRollback(t, "") })
	t.Run("different filesystem", func(t *testing.T) {
		dir, err := os.MkdirTemp("/dev/shm", "hamango-move-")
		if err != nil {
			t.Skipf("second filesystem unavailable: %v", err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		checkMoveRollback(t, dir)
	})
}

func checkMoveRollback(t *testing.T, external string) {
	root := t.TempDir()
	const original = "source.cbz"
	sourceRoot := root
	if external != "" {
		sourceRoot = external
	}
	fixture(t, sourceRoot, original)
	fixture(t, root, "Moon/01.cbz")
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, book := range lib.List() {
		if book.Source == original {
			id = book.ID
		}
	}
	if external == "" && id == "" {
		t.Fatal("source volume missing from catalog")
	}
	source := filepath.Join(sourceRoot, original)
	target := filepath.Join(root, "Moon", original)
	want, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`CREATE TRIGGER fail_move_index BEFORE INSERT ON shelf
		BEGIN SELECT RAISE(ABORT, 'injected move index failure'); END`); err != nil {
		t.Fatal(err)
	}
	ref := SeriesRef{LibraryID: lib.primaryID, Series: "Moon"}
	if _, err := lib.MoveServerVolume(context.Background(), ref, source, ""); err == nil || !strings.Contains(err.Error(), "injected move index failure") {
		t.Fatalf("expected index failure, got %v", err)
	}
	if after, err := os.Stat(source); err != nil || !os.SameFile(before, after) {
		t.Fatalf("original file was not restored: %v", err)
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination persisted after rollback: %v", err)
	}
	if external == "" {
		if book, ok := lib.Lookup(id); !ok || book.Path != source {
			t.Fatalf("live catalog lost original identity: %+v", book)
		}
		var savedSource string
		if err := store.db.QueryRow("SELECT source FROM volume_identity WHERE id=?", id).Scan(&savedSource); err != nil || savedSource != original {
			t.Fatalf("saved identity source = %q, error = %v", savedSource, err)
		}
	}
	if _, err := store.db.Exec("DROP TRIGGER fail_move_index"); err != nil {
		t.Fatal(err)
	}
	book, err := lib.MoveServerVolume(context.Background(), ref, source, "")
	if err != nil || (id != "" && book.ID != id) || book.Path != target {
		t.Fatalf("retry did not retain identity: %+v, %v", book, err)
	}
	if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source remains after successful move: %v", err)
	}
	if got, err := os.ReadFile(target); err != nil || !bytes.Equal(want, got) {
		t.Fatalf("target bytes differ: %v", err)
	}
}

func TestPublishStagedMoveRejectsChangedSource(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "source.cbz")
	fixture(t, root, "Moon/01.cbz")
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "source.cbz")
	target := filepath.Join(root, "Moon", "source.cbz")
	before, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	stage, err := stageCrossFilesystemMove(context.Background(), source, target)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(stage)
	if err := os.WriteFile(source, []byte("changed while copying"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := lib.publishServerMove(context.Background(), SeriesRef{lib.primaryID, "Moon"}, source, filepath.Base(source), before, stage, target); !errors.Is(err, ErrInvalidImport) {
		t.Fatalf("expected changed source rejection, got %v", err)
	}
	if data, err := os.ReadFile(source); err != nil || string(data) != "changed while copying" {
		t.Fatalf("source was changed by publication: %q, %v", data, err)
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination exists: %v", err)
	}
}

func TestStageImportStopsAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	directory := t.TempDir()
	reader := &cancelImportReader{cancel: cancel}
	_, err := stageImport(ctx, filepath.Join(directory, "volume.cbz"), reader)
	if !errors.Is(err, context.Canceled) || reader.reads != 1 {
		t.Fatalf("staging read %d chunks, error %v", reader.reads, err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging left files: %v, %v", entries, err)
	}
}

type cancelImportReader struct {
	cancel context.CancelFunc
	reads  int
}

func (r *cancelImportReader) Read(p []byte) (int, error) {
	r.reads++
	if r.reads > 1 {
		return 0, io.EOF
	}
	p[0] = 1
	r.cancel()
	return 1, nil
}
