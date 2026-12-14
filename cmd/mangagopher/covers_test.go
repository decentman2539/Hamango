package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mangagopher/internal/catalog"
	"mangagopher/internal/reader"
)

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
	book := lib.List()[0]
	if err := covers.Select(book.ID, 2, book.Pages); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan struct{})
	go func() { warmCovers(ctx, lib, covers); close(done) }()
	defer func() { cancel(); <-done }()
	wait := func(want int) {
		t.Helper()
		for {
			var count int
			if err := db.QueryRow("SELECT count(*) FROM covers WHERE thumbnail IS NOT NULL AND card IS NOT NULL").Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count == want {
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
	if err := db.QueryRow("SELECT page FROM covers WHERE book_id=?", book.ID).Scan(&page); err != nil || page != 2 {
		t.Fatal("lost selected page", page, err)
	}
	added, err := lib.AddLibrary("extra", makeLibrary())
	if err != nil {
		t.Fatal(err)
	}
	wait(2)
	var previews int
	if err := db.QueryRow("SELECT count(*) FROM covers WHERE page=1 AND length(first_preview)=0").Scan(&previews); err != nil || previews != 1 {
		t.Fatal("ordinary first page should reuse its cover", previews, err)
	}
	removed := lib.List()[1]
	if err := lib.RemoveLibrary(added.ID, covers.RemoveLibraryCovers); err != nil {
		t.Fatal(err)
	}
	if _, err := covers.WarmCover(ctx, removed.ID, removed.Path, removed.FileVersion(), removed.Pages); err != nil {
		t.Fatal(err)
	}
	wait(1)
}
