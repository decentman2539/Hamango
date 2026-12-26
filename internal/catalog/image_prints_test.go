package catalog

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestIndexedComparison(t *testing.T) {
	_, lib, _, left, right := recommendationFixture(t)
	for i := range lib.books {
		lib.books[i].Pages = 4
		lib.books[i].ads, _ = newMask([]int{2}, 4)
	}
	a, _ := lib.Lookup(left)
	b, _ := lib.Lookup(right)
	dir := t.TempDir()
	ctx := context.Background()
	var reads atomic.Int32
	probe := testWorkPages(func(_ context.Context, book Book, n int) ([]byte, error) {
		reads.Add(1)
		return workImage(39*n, 5, false), nil
	})
	build := func() {
		lib.ConfigureImageSearch(dir)
		if !lib.imageSearch.enabled {
			if err := lib.EnableImageSearch(ctx); err != nil {
				t.Fatal(err)
			}
		}
		<-lib.imageSearch.wake
		lib.buildImageIndex(ctx, probe)
	}
	build()
	if reads.Swap(0) != 6 {
		t.Fatal("expected one preview per body page")
	}
	check := func(wantReads int32) {
		t.Helper()
		lib.comparisons = comparisonCache{}
		build()
		if reads.Load() != 0 {
			t.Fatal("restarted index decoded pages")
		}
		got, err := lib.ComparePages(ctx, a, b, probe)
		if err != nil || got.Matched != 3 || got.Matches[1].Page != 3 || got.Similarity != 1 || reads.Load() != wantReads {
			t.Fatal("wrong comparison or unexpected preview reads", got, err, reads.Load())
		}
		reads.Store(0)
	}
	check(0)
	path := filepath.Join(dir, newImageEntry(&a).name+".prints")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[0] ^= 1
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	check(3) // invalid checksum: recompute just one book
	check(0)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check(3) // old index with no whole-page prints
	check(0)
	a.ads, _ = newMask([]int{3}, 4)
	if lib.indexedPagePrints(a) != nil {
		t.Fatal("stale page mapping reused")
	}
	lib.books[lib.byID[left]].ads = a.ads
	build()
	if _, err := os.Stat(path); !os.IsNotExist(err) || reads.Load() != 3 {
		t.Fatal("retired prints or unmodified book rebuilt incorrectly", err, reads.Load())
	}
}
