package catalog

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"mangagopher/internal/reader"
)

func adVolume(t *testing.T, root, name string, pages int) {
	t.Helper()
	f, err := os.Create(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for i := 1; i <= pages; i++ {
		if _, err := z.Create(fmt.Sprintf("%03d.png", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAdPagesReadingAndRestore(t *testing.T) {
	ctx := context.Background()
	s, lib, root, _, _ := recommendationFixture(t)
	adVolume(t, root, "Orbit 1.cbz", 75)
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	var book Book
	for _, b := range lib.List() {
		if b.Pages == 75 {
			book = b
		}
	}
	version := book.FileVersion()
	ads := []int{1, 4, 69, 70, 71, 72, 73, 74, 75}
	for _, bad := range [][]int{{0}, {76}, {2, 2}, nil} {
		if !errors.Is(lib.SetAdPages(ctx, book.ID, version, nil, bad), ErrAdPages) {
			t.Fatalf("accepted %v", bad)
		}
	}
	if err := lib.SetAdPages(ctx, book.ID, version, nil, ads); err != nil {
		t.Fatal(err)
	}
	if err := lib.SetAdPages(ctx, book.ID, version, nil, []int{3}); !errors.Is(err, ErrAdConflict) {
		t.Fatal("stale edit", err)
	}
	reopened, err := Load(root, s.db)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := reopened.Lookup(book.ID)
	if !slices.Equal(got.AdPages(), ads) || got.Pages != 75 || got.coverPage(1) != 2 || got.coverPage(7) != 7 {
		t.Fatalf("lost marks: %v", got.AdPages())
	}
	if pages, total := got.BodyPages(0, 3); total != 66 || !slices.Equal(pages, []int{2, 3, 5}) {
		t.Fatalf("first body window %v of %d", pages, total)
	}
	if pages, total := got.BodyPages(64, 24); total != 66 || !slices.Equal(pages, []int{67, 68}) {
		t.Fatalf("last body window %v of %d", pages, total)
	}
	prog, err := reader.New(s.db)
	if err != nil {
		t.Fatal(err)
	}
	if err := prog.Save(1, book.ID, 68); err != nil {
		t.Fatal(err)
	}
	check := func(completed bool) {
		t.Helper()
		cards, err := s.ReadingCards(1, []string{book.LibraryID}, true, 10, 0)
		if err != nil || (len(cards) == 0) != completed {
			t.Fatal("ongoing", cards, err)
		}
		result, err := s.Shelf(ctx, ShelfFilter{Libraries: []string{book.LibraryID}, UserID: 1, IncludeProgress: true, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range result.Items {
			if item.ID == book.ID && item.Completed != completed {
				t.Fatal(item)
			}
		}
	}
	check(true)
	cards, err := s.ReadingCards(1, []string{book.LibraryID}, false, 10, 0)
	if err != nil || len(cards) != 1 || cards[0].Page != 66 || cards[0].Book.Pages != 66 {
		t.Fatal("history should show body progress", cards, err)
	}
	if err := reopened.SetAdPages(ctx, book.ID, version, ads, []int{}); err != nil {
		t.Fatal(err)
	}
	check(false)
	if pos, err := prog.Page(1, book.ID); err != nil || pos != 68 {
		t.Fatal(pos, err)
	}
	if err := reopened.SetAdPages(ctx, book.ID, version, nil, ads); err != nil {
		t.Fatal(err)
	}
	adVolume(t, root, "Orbit 1.cbz", 4)
	if err := reopened.SetAdPages(ctx, book.ID, version, ads, []int{}); !errors.Is(err, ErrAdConflict) {
		t.Fatal("changed on disk", err)
	}
	if _, err := reopened.Refresh(); err != nil {
		t.Fatal(err)
	}
	for _, b := range reopened.List() {
		if len(b.AdPages()) != 0 {
			t.Fatal("replacement inherited hidden pages")
		}
	}
}

func TestAdPagesMatching(t *testing.T) {
	ctx := context.Background()
	s, lib, _, a, b := recommendationFixture(t)
	for i := range lib.books {
		book := &lib.books[i]
		book.Title = "Night Journey 1"
		book.Pages = 30
		if book.ID == a {
			book.Pages = 40
		}
	}
	before, _ := lib.Lookup(a)
	ads := []int{1, 3, 20, 34, 35, 36, 37, 38, 39, 40}
	var cache workCache
	run := func(marked bool, cold bool) {
		t.Helper()
		if err := s.WarmRecommendations(ctx, lib); err != nil {
			t.Fatal(err)
		}
		preview := testWorkPages(func(_ context.Context, book Book, n int) ([]byte, error) {
			if cold {
				t.Errorf("unexpected decode after restart %s %d", book.ID, n)
			}
			seed := n
			if book.ID == a {
				i, ad := slices.BinarySearch(ads, n)
				if ad {
					if marked {
						t.Errorf("sampled ad %d", n)
					}
					seed = 1000 + n
				} else {
					seed = n - i
				}
			}
			return workImage(seed*67, 6, false), nil
		})
		if err := s.matchWorks(ctx, lib, preview, &cache); err != nil {
			t.Fatal(err)
		}
		if marked && !cache.editions[s.recommendations.books[a]][s.recommendations.books[b]] {
			t.Fatal("did not group the same 30 body pages")
		}
	}
	run(false, false)
	untouched := cache.heads[b]
	if err := lib.SetAdPages(ctx, a, before.FileVersion(), nil, ads); err != nil {
		t.Fatal(err)
	}
	run(true, false)
	if cache.heads[b] != untouched {
		t.Fatal("reloaded unrelated book samples")
	}
	cache = workCache{}
	run(true, true)
	if err := lib.SetAdPages(ctx, a, before.FileVersion(), ads, []int{2, 3, 20, 34, 35, 36, 37, 38, 39, 40}); err != nil {
		t.Fatal(err)
	}
	run(false, false)
	if *cache.heads[a] == *cache.heads[b] {
		t.Fatal("same number of exclusions reused stale head")
	}
}

func TestAdPagesRefreshBackground(t *testing.T) {
	s, lib, _, id, _ := recommendationFixture(t)
	lib.books[lib.byID[id]].Pages = 6
	b, _ := lib.Lookup(id)
	runIndex(t, s, lib, nil)
	wait := func(count int) {
		t.Helper()
		awaitIndex(t, func() bool {
			idx := &s.recommendations
			idx.mu.RLock()
			defer idx.mu.RUnlock()
			item := idx.books[id]
			return item != nil && item.pages == count
		})
	}
	wait(6)
	if err := lib.SetAdPages(context.Background(), id, b.FileVersion(), nil, []int{2, 6}); err != nil {
		t.Fatal(err)
	}
	wait(4)
	if err := lib.SetAdPages(context.Background(), id, b.FileVersion(), []int{2, 6}, []int{}); err != nil {
		t.Fatal(err)
	}
	wait(6)
}

func TestAdSuggestionsRequireConfirmedSequence(t *testing.T) {
	s, lib, _, a, b := recommendationFixture(t)
	ctx := context.Background()
	for i := range lib.books {
		lib.books[i].Pages = 10
	}
	source, _ := lib.Lookup(a)
	target, _ := lib.Lookup(b)
	var x, y pagePrint
	for i := range x {
		x[i] = 0xaa
		y[i] = 0x33
	}
	for _, book := range []Book{source, target} {
		in := &indexedBook{recommendationInput: recommendationFields(&book)}
		// The only matching pair crosses the boundary between windows.
		if err := s.storePrints(ctx, []workWindow{{in, 1}, {in, 6}}, []*workPrint{{y, x, x, {}, x}, {y, {}, {}, x, x}}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want ...int) {
		t.Helper()
		got, err := s.AdSuggestions(ctx, target)
		if err != nil || !slices.Equal(got, want) {
			t.Fatal(got, err)
		}
	}
	check()
	for _, change := range []struct{ old, next []int }{{nil, []int{5}}, {[]int{5}, []int{}}, {nil, []int{5, 6}}, {[]int{5, 6}, []int{6}}, {[]int{6}, []int{}}} {
		if err := lib.SetAdPages(ctx, a, source.FileVersion(), change.old, change.next); err != nil {
			t.Fatal(err)
		}
		if len(change.next) == 2 {
			check(5, 6)
		} else {
			check()
		}
	}
}
