package catalog

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type physicalSamples struct{ samplePages }

func (p physicalSamples) SourceOrder(context.Context, []int) []int { return []int{2, 0, 3, 1} }

func TestImagePhysicalOrder(t *testing.T) {
	_, lib, _, id, _ := recommendationFixture(t)
	b, _ := lib.Lookup(id)
	b.Pages = 6
	b.ads, _ = newMask([]int{1, 4}, b.Pages)
	e := newImageEntry(&b)
	dir := t.TempDir()
	lib.imageSearch.dir = dir
	ctx := context.Background()
	var reads []int
	broken := false
	source := samplePages(func(ctx context.Context, n int) ([]byte, error) {
		reads = append(reads, n)
		if broken && (n == 2 || n == 5) {
			return nil, errors.New("bad page")
		}
		return workImage(n*41, 10, false), nil
	})
	run := func(src WorkPreviews, want []int, missing int) {
		t.Helper()
		reads = nil
		count, err := lib.writeImageEntry(ctx, b, e, func(Book, string) WorkPreviews { return src }, new(imageBuild))
		if count != missing || (err != nil) != (missing != 0) || !slices.Equal(reads, want) {
			t.Fatal(count, err, reads, want)
		}
	}
	read := func(suffix string) []byte {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, e.name+suffix))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	run(source, []int{2, 3, 5, 6}, 0)
	features, prints := read(""), read(".prints")
	physical := physicalSamples{source}
	run(physical, []int{5, 2, 6, 3}, 0)
	if !bytes.Equal(features, read("")) || !bytes.Equal(prints, read(".prints")) {
		t.Fatal("physical order changed index or prints")
	}
	broken = true
	run(physical, []int{5, 2, 6, 3}, 2)
	broken = false
	e.partial = true
	run(physical, []int{5, 2}, 0)
	if !bytes.Equal(features, read("")) {
		t.Fatal("partial repair reordered pages")
	}
}

func TestImagePhysicalOrderSpill(t *testing.T) {
	const pages = 90
	dir := t.TempDir()
	build := func(reverse bool) []byte {
		draft := imageFeatureFile{pages: pages}
		defer draft.close()
		if reverse {
			draft.records = make([]imageRecord, pages)
		}
		for i := range pages {
			if reverse {
				i = pages - i - 1
			}
			data := bytes.Repeat([]byte{byte(i)}, 2+8*220*32)
			data[0], data[1] = 220, 32
			if i == 0 || i == pages-1 {
				data = nil
			}
			if err := draft.appendPage(dir, i, data, i == 0); err != nil {
				t.Fatal(err)
			}
		}
		f, err := os.CreateTemp(dir, "out")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := draft.write(f); err != nil || draft.spill == nil || len(draft.dense) == 0 {
			t.Fatal("need spill and in-memory tail", err)
		}
		raw, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if !bytes.Equal(build(false), build(true)) {
		t.Fatal("reordered spill changed index")
	}
}
