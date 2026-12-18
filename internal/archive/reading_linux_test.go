package archive

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func tinyVolume(t *testing.T, path, first string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, name := range []string{"10.jpg", "2." + first, "._1.png"} {
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	when := time.Unix(1700000000, 0)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

func TestReadingIndexReplacement(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	a, b := filepath.Join(dir, "book.cbz"), filepath.Join(dir, "new.zip")
	tinyVolume(t, a, "png")
	tinyVolume(t, b, "gif")
	old, kind, err := OpenPage(ctx, a, 1)
	if err != nil || kind != "image/png" {
		t.Fatal(kind, err)
	}
	defer old.Close()
	if err := os.Rename(b, a); err != nil {
		t.Fatal(err)
	}
	fresh, kind, err := OpenPage(ctx, a, 1)
	if err != nil || kind != "image/gif" {
		t.Fatal(kind, err)
	}
	defer fresh.Close()
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := OpenPage(ctx, a, 1); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for r, want := range map[io.Reader]string{old: "2.png", fresh: "2.gif"} {
		data, err := io.ReadAll(r)
		if err != nil || string(data) != want {
			t.Fatal(string(data), err)
		}
	}
}

func TestReadingIndexConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.zip")
	tinyVolume(t, path, "png")
	const n = 32
	var wg sync.WaitGroup
	var members [n]memberSource
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := OpenForReading(context.Background(), path)
			if err != nil {
				t.Error(err)
				return
			}
			defer v.Close()
			members[i] = v.Pages[0].memberSource
			r, err := v.Pages[i%2].Open()
			if err != nil {
				t.Error(err)
				return
			}
			defer r.Close()
			contents, err := io.ReadAll(r)
			if err != nil || string(contents) != v.Pages[i%2].Name {
				t.Error(err, string(contents))
			}
		}()
	}
	wg.Wait()
	for _, m := range members {
		if m == nil || m != members[0] {
			t.Fatal("directory parsed more than once")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := OpenPage(ctx, path, 2); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestReadingIndexEviction(t *testing.T) {
	a, b := filepath.Join(t.TempDir(), "a.zip"), filepath.Join(t.TempDir(), "b.zip")
	tinyVolume(t, a, "png")
	tinyVolume(t, b, "gif")
	for _, limit := range []int64{1, 1 << 20} {
		cache := newReadingCache(1, limit)
		open := func(path string) *Volume {
			v, err := cache.open(context.Background(), path)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		held := open(a)
		if cache.idleBytes() != 0 {
			t.Fatal("active archive included in idle cache")
		}
		open(b).Close()
		if (cache.idleBytes() > 0) != (limit > 1) {
			t.Fatal("idle archive accounting ignores budget")
		}
		next := open(a)
		if held.Pages[0].memberSource != next.Pages[0].memberSource {
			t.Fatal("reparsed a directory while still in use")
		}
		next.Close()
		r, err := held.Pages[0].Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		held.Close()
		if err != nil || string(data) != "2.png" {
			t.Fatal(err, string(data))
		}
		if cache.bytes > limit || len(cache.entries) > 1 {
			t.Fatal("cache exceeds limit")
		}
		open(b).Close()
		after := open(a)
		if after.Pages[0].memberSource == held.Pages[0].memberSource {
			t.Fatal("did not evict idle index")
		}
		after.Close()
		for _, e := range cache.entries {
			if e.file != nil {
				t.Fatal("idle index retained open file")
			}
		}
	}
}

func TestReadingSizeCache(t *testing.T) {
	ctx := context.Background()
	const path = "../reader/testdata/jpeg-orientation.cbz"
	v, err := OpenForReading(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if _, err := PageSizes(ctx, path, 7); err == nil {
		t.Fatal("accepted stale count")
	}
	got, err := PageSizes(ctx, path, 8)
	if err != nil {
		t.Fatal(err)
	}
	got[0] = PageSize{}
	if v.dimensions == nil || len(v.dimensions.pages) != 8 {
		t.Fatal("missing page size cache")
	}
	again, err := PageSizes(ctx, path, 8)
	if err != nil || again[0].Width != 80 {
		t.Fatal(again, err)
	}
	v.dimensions.busy <- struct{}{}
	defer func() { <-v.dimensions.busy }()
	timeout, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if _, err := PageSizes(timeout, path, 8); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
