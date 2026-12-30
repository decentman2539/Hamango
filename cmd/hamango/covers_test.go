package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hamango/internal/catalog"
	"hamango/internal/reader"
	"hamango/internal/scan"
)

func TestWarmFirstCoverBeforeScanCompletes(t *testing.T) {
	db, err := catalog.OpenDatabase(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	covers, err := reader.NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer covers.Close()
	root := t.TempDir()
	data, err := os.ReadFile("../../internal/reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"1.cbz", "2.cbz"} {
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	lib, err := catalog.Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	lib.AcquireBackgroundRead = covers.AcquireBackgroundRead
	covers.BindCoverSource(lib.CoverSource)
	changes := lib.FileChanges()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan struct{})
	go func() { warmCovers(ctx, lib, covers, changes); close(done) }()
	defer func() { cancel(); <-done }()
	warmed := false
	_, err = lib.ScanLibraryWithProgress(context.Background(), "", false, func(p scan.Progress) {
		if p.Published != 1 || warmed {
			return
		}
		for ctx.Err() == nil {
			s, err := covers.CacheStats(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if s.Covers.Count == 1 {
				warmed = true
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
	if err != nil || !warmed {
		t.Fatal("cover not ready during first scan", err)
	}
}

func TestWarmCoversOnStartupAndAdd(t *testing.T) {
	db, err := catalog.OpenDatabase(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	covers, err := reader.NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer covers.Close()
	makeLibrary := func() string {
		dir := t.TempDir()
		data, err := os.ReadFile("../../internal/reader/testdata/jpeg-orientation.cbz")
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "sample.cbz"), data, 0600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	lib, err := catalog.Load(makeLibrary(), db)
	if err != nil {
		t.Fatal(err)
	}
	covers.BindCoverSource(lib.CoverSource)
	book := lib.List()[0]
	if err := covers.Select(book.ID, 2, book.Pages); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan struct{})
	go func() { warmCovers(ctx, lib, covers, lib.FileChanges()); close(done) }()
	defer func() { cancel(); <-done }()
	wait := func(want int) {
		t.Helper()
		for {
			s, err := covers.CacheStats(ctx)
			count := int(s.Covers.Count)
			if err != nil {
				t.Fatal(err)
			}
			if count == want && !s.Warm.Running {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("got %d covers, want %d", count, want)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	wait(1)
	var page int
	if err := db.QueryRow("SELECT page FROM cover_choices WHERE book_id=?", book.ID).Scan(&page); err != nil || page != 2 {
		t.Fatal("lost selected page", page, err)
	}
	added, err := lib.AddLibrary("extra", makeLibrary(), true)
	if err != nil {
		t.Fatal(err)
	}
	wait(2)
	removed := lib.List()[1]
	if img, err := covers.FirstPreview(ctx, removed.ID, removed.Path, removed.FileVersion()); err != nil || len(img) == 0 {
		t.Fatal("missing first preview", err)
	}
	if err := covers.ClearCache(ctx, "covers", added.ID); err != nil {
		t.Fatal(err)
	}
	wait(1)
	if err := lib.QueueCoverWarm(added.ID); err != nil {
		t.Fatal(err)
	}
	wait(2)
	if err := lib.RemoveLibrary(added.ID, covers.RemoveLibraryCovers); err != nil {
		t.Fatal(err)
	}
	if _, err := covers.WarmCover(ctx, removed.ID, removed.Path, removed.FileVersion(), removed.Pages); err != nil {
		t.Fatal(err)
	}
	wait(1)
}
