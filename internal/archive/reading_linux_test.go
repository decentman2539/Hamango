package archive

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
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
	checked := func() context.Context {
		info, err := os.Stat(a)
		if err != nil {
			t.Fatal(err)
		}
		return WithReadingVersion(ctx, a, FileVersion(info))
	}
	original := checked()
	held, err := OpenForReading(original, a)
	if err != nil {
		t.Fatal(err)
	}
	old, kind, err := OpenPage(original, a, 1)
	held.Close()
	if err != nil || kind != "image/png" {
		t.Fatal(kind, err)
	}
	defer old.Close()
	other, kind, err := OpenPage(original, b, 1)
	if err != nil || kind != "image/gif" {
		t.Fatal("reused stamp across paths", kind, err)
	}
	other.Close()
	if err := os.Rename(b, a); err != nil {
		t.Fatal(err)
	}
	updated := checked()
	fresh, kind, err := OpenPage(updated, a, 1)
	if err != nil || kind != "image/gif" {
		t.Fatal(kind, err)
	}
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
	fresh.Close()
	if _, _, err := OpenPage(updated, a, 1); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("reused an idle file", err)
	}
}

func TestReadingPendingCancellation(t *testing.T) {
	// The first reader still owns the file while it builds the directory.
	cache := newReadingCache(1, 1024)
	entry := &readingIndex{users: 1, ready: make(chan struct{})}
	cache.entries["stamp"] = entry
	path := filepath.Join(t.TempDir(), "missing.zip")
	ctx, cancel := context.WithTimeout(WithReadingVersion(context.Background(), path, "stamp"), 20*time.Millisecond)
	defer cancel()
	if _, err := cache.open(ctx, path); !errors.Is(err, context.DeadlineExceeded) || entry.users != 1 {
		t.Fatalf("waiting for directory: err=%v users=%d", err, entry.users)
	}
}

func TestReadingIndexConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.zip")
	tinyVolume(t, path, "png")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	checked := WithReadingVersion(context.Background(), path, FileVersion(info))
	const n = 32
	var wg sync.WaitGroup
	var members [n]memberSource
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := OpenForReading(checked, path)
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

func BenchmarkActiveZIP(b *testing.B) {
	const path = "../reader/testdata/jpeg-orientation.cbz"
	info, err := os.Stat(path)
	if err != nil {
		b.Fatal(err)
	}
	stamp := FileVersion(info)
	held, err := OpenForReading(context.Background(), path)
	if err != nil {
		b.Fatal(err)
	}
	defer held.Close()
	b.ResetTimer()
	for range b.N {
		ctx := WithReadingVersion(context.Background(), path, stamp)
		v, err := OpenForReading(ctx, path)
		if err != nil {
			b.Fatal(err)
		}
		v.Close()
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

func TestReadingSizeBatches(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "strip.cbz")
	data, err := os.ReadFile("../reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	v, err := OpenForReading(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	// Instrument just this fixture's index. Fail one page once, then cancel
	// a later batch after it has opened its first stream.
	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	opens := make([]int, len(v.Pages))
	for i, page := range v.Pages {
		v.Pages[i].memberSource = openFunc(func() (io.ReadCloser, error) {
			opens[i]++
			if i == 3 && opens[i] == 1 {
				return nil, io.ErrUnexpectedEOF
			}
			if i == 5 && opens[i] == 1 {
				cancel()
			}
			return page.Open()
		})
	}
	sample := func(pages ...int) []PageSize {
		t.Helper()
		sizes, err := SamplePageSizes(ctx, path, 8, pages, false)
		if err != nil || len(sizes) != len(pages) {
			t.Fatal(sizes, err)
		}
		return sizes
	}
	sample(1, 5, 8)[0] = PageSize{}
	if sizes := sample(1, 4, 5); !slices.Equal(sizes, []PageSize{{80, 40}, {}, {40, 80}}) {
		t.Fatal(sizes)
	}
	if _, err := SamplePageSizes(canceled, path, 8, []int{6, 7}, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if sizes := sample(4, 5, 6); !slices.Equal(sizes, []PageSize{{80, 40}, {40, 80}, {40, 80}}) {
		t.Fatal(sizes)
	}
	all, err := PageSizes(ctx, path, 8)
	if err != nil || len(all) != 8 || all[1].Width != 80 || all[6].Width != 40 {
		t.Fatal(all, err)
	}
	all[7] = PageSize{}
	if sample(8)[0].Height != 80 || !slices.Equal(opens, []int{1, 1, 1, 2, 1, 2, 1, 1}) {
		t.Fatalf("header reads: %v", opens)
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
