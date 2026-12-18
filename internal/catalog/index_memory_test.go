package catalog

import (
	"context"
	"os"
	"strings"
	"testing"
	"unsafe"
)

func TestIndexMemoryFollowsPublication(t *testing.T) {
	s, lib, root, id, _ := recommendationFixture(t)
	// Eight elements have the same capacity on the initial build and on
	// the first copy-on-write refresh. A single edit is incremental.
	for _, name := range []string{"A.cbz", "B.cbz", "C.cbz", "D.cbz", "E.cbz", "F.cbz"} {
		workFixture(t, root, name)
	}
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	cold := lib.IndexMemory(nil)
	if cold.CatalogBytes < 8*int64(unsafe.Sizeof(Book{})) || cold.TagBytes != 0 || cold.RecommendationBytes != 0 || cold != lib.IndexMemory(s) {
		t.Fatalf("unexpected cold indexes: %+v", cold)
	}
	warm := func() IndexMemory {
		t.Helper()
		if err := s.WarmTagIndex(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := s.WarmRecommendations(context.Background(), lib); err != nil {
			t.Fatal(err)
		}
		return lib.IndexMemory(s)
	}
	before := warm()
	if before.CatalogBytes != cold.CatalogBytes || before.TagBytes <= 0 || before.RecommendationBytes <= 0 {
		t.Fatalf("unexpected warm indexes: %+v", before)
	}

	for range 2 {
		tag := "女性:" + strings.Repeat("a", 1024)
		if err := s.Replace(id, []string{tag}); err != nil {
			t.Fatal(err)
		}
		if got := lib.IndexMemory(s); got != before {
			t.Fatalf("pending changes replaced the published totals: %+v -> %+v", before, got)
		}
		after := warm()
		if after.TagBytes < before.TagBytes+int64(len(tag)) || after.RecommendationBytes < before.RecommendationBytes+int64(len(tag)) {
			t.Fatalf("edited tag was not counted: %+v -> %+v", before, after)
		}
		if err := s.Replace(id, nil); err != nil {
			t.Fatal(err)
		}
		if got := warm(); got != before {
			t.Fatalf("removed tag left stale bytes: %+v -> %+v", before, got)
		}
	}

	summary := strings.Repeat("长", 4096)
	if _, err := lib.PatchMetadata(id, map[string]*string{"summary": &summary}); err != nil {
		t.Fatal(err)
	}
	growth := lib.IndexMemory(s).CatalogBytes - before.CatalogBytes
	if growth < int64(len(summary)) || growth > int64(len(summary))+32 {
		t.Fatalf("edited summary should be counted once, grew by %d bytes", growth)
	}
	if _, err := lib.PatchMetadata(id, map[string]*string{"summary": nil}); err != nil {
		t.Fatal(err)
	}
	if got := lib.IndexMemory(s); got != before {
		t.Fatalf("removing an edit did not restore totals: %+v -> %+v", before, got)
	}
	for _, b := range lib.List() {
		if err := os.Remove(b.Path); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	if empty := warm(); empty != (IndexMemory{}) {
		t.Fatalf("empty shelf retained indexes: %+v", empty)
	}
}

func TestIndexMemoryCountsSharedLabelsOnce(t *testing.T) {
	s, lib, _, id, _ := recommendationFixture(t)
	label := "其他:" + strings.Repeat("x", 4096)
	if err := s.Replace(id, []string{label}); err != nil {
		t.Fatal(err)
	}
	if err := s.WarmTagIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.WarmRecommendations(context.Background(), lib); err != nil {
		t.Fatal(err)
	}
	shared := lib.IndexMemory(s)
	// A separate cold builder without the tag snapshot reads and owns its labels.
	other := &Tags{db: s.db, reads: s.reads}
	if err := other.WarmRecommendations(context.Background(), lib); err != nil {
		t.Fatal(err)
	}
	owned := lib.IndexMemory(other)
	if shared.TagBytes < int64(len(label)) || owned.RecommendationBytes-shared.RecommendationBytes < int64(len(label)) {
		t.Fatalf("tag labels should be charged to their owner: shared %+v, owned %+v", shared, owned)
	}
	// A title edit changes shelf order but must not create another retained
	// copy of labels still accounted for only by the tag index.
	title := "New title"
	if _, err := lib.PatchMetadata(id, map[string]*string{"title": &title}); err != nil {
		t.Fatal(err)
	}
	if err := s.WarmTagIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.WarmRecommendations(context.Background(), lib); err != nil {
		t.Fatal(err)
	}
	entry := s.recommendations.books[id]
	for _, b := range s.filter.Load().books {
		if b.id == id && entry.sharedLabels && &b.tags[0] != &entry.labels[0] {
			t.Fatal("title edit detached labels still counted as shared")
		}
	}
}

func TestIndexMemoryDuringRefresh(t *testing.T) {
	s, lib, _, id, _ := recommendationFixture(t)
	runIndex(t, s, lib, nil)
	awaitIndex(t, func() bool {
		m := lib.IndexMemory(s)
		return m.TagBytes > 0 && m.RecommendationBytes > 0
	})
	before := lib.IndexMemory(s)
	title := strings.Repeat("Forest", 64)
	if _, err := lib.PatchMetadata(id, map[string]*string{"title": &title}); err != nil {
		t.Fatal(err)
	}
	awaitIndex(t, func() bool {
		m := lib.IndexMemory(s)
		return m.CatalogBytes > before.CatalogBytes && m.TagBytes > before.TagBytes && m.RecommendationBytes > before.RecommendationBytes
	})
	if _, err := lib.PatchMetadata(id, map[string]*string{"title": nil}); err != nil {
		t.Fatal(err)
	}
	awaitIndex(t, func() bool { return lib.IndexMemory(s) == before })
}

func BenchmarkIndexMemory50k(b *testing.B) {
	s, lib := recommendationSamples(b, 50000)
	lib.publishBooks(lib.books, lib.byID, false)
	if err := s.WarmTagIndex(context.Background()); err != nil {
		b.Fatal(err)
	}
	if err := s.WarmRecommendations(context.Background(), lib); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		lib.IndexMemory(s)
	}
}
