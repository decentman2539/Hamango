package catalog

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"sync/atomic"
	"testing"
)

func TestWorkContentClusters(t *testing.T) {
	var cache workCache
	s, lib, root, a, b := recommendationFixture(t)
	workFixture(t, root, "Orbit 1.cbz")
	workFixture(t, root, "Orbit 1-4.cbz")
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var c, d string
	lib.mu.Lock()
	for i := range lib.books {
		book := &lib.books[i]
		book.Pages = 100
		book.Bytes = 100
		switch book.ID {
		case a:
			book.Title = "Orbit 1"
		case b:
			book.Title = "Orbit 9"
			book.Bytes = 300
			book.Pages = 103
		default:
			if c == "" {
				c = book.ID
				book.Title = "Orbit 1"
				book.Bytes = 200
			} else {
				d = book.ID
				book.Title = "Orbit 1-4"
				book.Pages = 123
				book.Bytes = 500
			}
		}
	}
	lib.mu.Unlock()
	var calls atomic.Int32
	preview := func(_ context.Context, book Book, page int) ([]byte, error) {
		calls.Add(1)
		if book.ID == b {
			page -= 3
		}
		if book.ID == c && page > 10 && page <= 90 {
			page += 1000
		}
		rng := rand.New(rand.NewPCG(uint64(page), 3121))
		return workImage(int(rng.Uint32()), 4+len(book.Title), book.ID == b), nil
	}
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	all := func(string) bool { return true }
	check := func() {
		t.Helper()
		if err := s.matchWorks(ctx, lib, testWorkPages(preview), &cache); err != nil {
			t.Fatal(err)
		}
		rows, n, err := s.WorkSeriesPage(ctx, lib, all, CollectionFilter{}, 0, 24)
		if err != nil || n != 1 || rows[0].Count != 3 || rows[0].Editions != 4 {
			t.Fatalf("clusters %v, %v", rows, err)
		}
		_, page, err := s.WorkSeriesMembers(ctx, lib, rows[0].ID, 1, all, 0, 24, false)
		if err != nil || len(page.Items) != 3 {
			t.Fatal(page, err)
		}
		var ids []string
		for _, item := range page.Items {
			ids = append(ids, item.ID)
		}
		if slices.Contains(ids, a) || !slices.Contains(ids, b) || !slices.Contains(ids, c) || !slices.Contains(ids, d) {
			t.Fatalf("wrong representatives %v, expected %v", ids, []string{b, c, d})
		}
		got, err := s.Recommendations(ctx, lib, a, 1, all, 8)
		if err != nil || len(got) != 2 || got[0].ID == b || got[1].ID == b {
			t.Fatal(got, err)
		}
	}
	check()
	if n := calls.Swap(0); n > 4*30 || n <= 20 {
		t.Fatal("unexpected sampling", n)
	}
	check()
	if calls.Load() != 0 {
		t.Fatal("cached samples read again")
	}
}

func TestWorkEditionBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name               string
		pages, front, back int
		want               bool
	}{
		{"short insert", 20, 1, 1, true},
		{"short shifted", 22, 0, 0, true},
		{"scattered inserts", 436, 0, 17, true},
		{"front and back", 100, 3, 4, true},
		{"long intro", 300, 13, 0, true},
		{"long credits", 300, 0, 14, true},
		{"extra chapter", 300, 0, 45, false},
		{"extra chapter with shared end credits", 300, 0, 55, false},
		{"different ending", 90, 0, 22, false},
		{"long book", 4000, 1, 4, true},
		{"same edges different short body", 24, 0, 0, false},
		{"same edges different middle", 300, 0, 0, false},
		{"interior chapter", 300, 0, 40, false},
		{"long book with extra chapter", 4000, 0, 50, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			var store Tags
			idx := &store.recommendations
			a := indexRecommendation(recommendationInput{id: "a", title: "Orbit", pages: tc.pages}, nil)
			b := indexRecommendation(recommendationInput{id: "b", title: "Orbit", pages: tc.pages + tc.front + tc.back}, nil)
			if err := idx.publish(ctx, []*indexedBook{a, b}, nil, true); err != nil {
				t.Fatal(err)
			}
			var reads, failed atomic.Int64
			read := func(book *indexedBook, start int) (*workPrint, error) {
				var p workPrint
				for i := range p {
					if start+i > book.pages {
						break
					}
					reads.Add(1)
					n := start + i
					if book == b {
						n -= tc.front
						switch tc.name {
						case "short shifted":
							if n > 1 {
								n--
							}
						case "scattered inserts":
							if n > 100 && n <= 200 {
								n -= min(17, (n-100)/5)
							}
							if n > 200 {
								n -= 17
							}
						case "same edges different short body":
							if n > 10 && n <= 14 {
								n += 1000
							}
						case "same edges different middle":
							if n > 100 && n <= 200 {
								n += 1000
							}
						case "interior chapter", "long book with extra chapter":
							if n > tc.pages/2+tc.back {
								n -= tc.back
							} else if n > tc.pages/2 {
								n += 10000
							}
						}
						if tc.name == "extra chapter with shared end credits" && n > book.pages-6 {
							n -= tc.back
						}
					}
					rng := rand.New(rand.NewPCG(uint64(n), 1))
					for j := range p[i] {
						p[i][j] = byte(rng.Uint32())
					}
				}
				return &p, nil
			}
			if err := store.matchEditions(ctx, idx.matchRevision, &workCache{windows: editionSamples{}}, map[workWindow]bool{}, windowReader{sample: read}, &failed); err != nil {
				t.Fatal(err)
			}
			if got := idx.editions[a][b]; got != tc.want {
				t.Errorf("match = %v, want %v", got, tc.want)
			}
			if reads.Load() > 80 {
				t.Fatalf("read %d pages", reads.Load())
			}
		})
	}
}

func TestWorkEditionNoBridge(t *testing.T) {
	a, b, c := &indexedBook{}, &indexedBook{}, &indexedBook{}
	a.id, b.id, c.id = "a", "b", "c"
	b.bytes = 100
	links := editionLinks{}
	links.connect(a, b)
	links.connect(b, c)
	for _, visible := range [][]*indexedBook{{a, b, c}, {a, c}, {c, b, a}} {
		group, heads := links.cluster(visible)
		if len(group) != 2 || heads[a] == heads[c] {
			t.Fatal("joined through intermediary")
		}
	}
}

// Compare the bit-parallel implementation with scalar dynamic programming
// over gapped sequences, repeated frames and distances around the threshold.
func TestWorkOrderedAlignment(t *testing.T) {
	rng := rand.New(rand.NewPCG(99, 8))
	var patterns [9]pagePrint
	for i := range patterns {
		for j := range patterns[i] {
			patterns[i][j] = byte(rng.Uint32())
		}
	}
	sequence := func() []pagePrint {
		out := make([]pagePrint, rng.IntN(maxSegment+1))
		for i := range out {
			p := patterns[rng.IntN(len(patterns))]
			for j, limit := 0, rng.IntN(46); j < limit; j++ {
				p[j/8] ^= 1 << (j % 8)
			}
			out[i] = p
		}
		return out
	}
	for range 300 {
		a, b := sequence(), sequence()
		var table [maxSegment + 1][maxSegment + 1]int
		for i, x := range a {
			for j, y := range b {
				v := max(table[i+1][j], table[i][j+1])
				if distance(x, y) <= 42 {
					v = max(v, table[i][j]+1)
				}
				table[i+1][j+1] = v
			}
		}
		expected := table[len(a)][len(b)]
		for minimum := 0; minimum <= max(len(a), len(b))+1; minimum++ {
			got := aligned(a, b, minimum)
			if got >= minimum != (expected >= minimum) || expected >= minimum && got != expected {
				t.Fatalf("lengths %d and %d, minimum %d: expected %d matches, got %d", len(a), len(b), minimum, expected, got)
			}
		}
	}
}

// One 21–26 page book can participate in both full short-story comparisons
// and the head/tail path. Compare every short pair to unpruned alignment.
func TestWorkShortEditionCoverage(t *testing.T) {
	ctx := context.Background()
	var store Tags
	idx := &store.recommendations
	var books []*indexedBook
	samples := editionSamples{}
	for n := 4; n <= 26; n++ {
		for offset := 0; offset < 4; offset++ {
			id := fmt.Sprintf("%d-%d", n, offset)
			b := indexRecommendation(recommendationInput{id: id, title: "Orbit", pages: n}, nil)
			books = append(books, b)
			for first := 1; first <= n; first += 5 {
				p := new(workPrint)
				for j := range p {
					page := first + j - offset
					if page <= 0 || page%11 == 0 || first+j > n {
						continue
					}
					if page%7 == 0 {
						page--
					}
					rng := rand.New(rand.NewPCG(uint64(page), 121))
					for k := range p[j] {
						p[j][k] = byte(rng.Uint32())
					}
				}
				samples[workWindow{b, first}] = p
			}
		}
	}
	if err := idx.publish(ctx, books, nil, true); err != nil {
		t.Fatal(err)
	}
	var failed atomic.Int64
	read := windowReader{sample: func(b *indexedBook, first int) (*workPrint, error) { return new(workPrint), nil }}
	used := map[workWindow]bool{}
	// Retain the independently prepared short-story windows for the oracle.
	reference := maps.Clone(samples)
	if err := store.matchEditions(ctx, idx.matchRevision, &workCache{windows: samples}, used, read, &failed); err != nil {
		t.Fatal(err)
	}
	for i, a := range books {
		if a.pages > 20 {
			break
		}
		for _, b := range books[i+1:] {
			matches := orderedMatches(reference.segment(a, 1, a.pages), reference.segment(b, 1, b.pages))
			want := plausible(a, b) && matches >= 4 && 3*matches >= 2*b.pages
			if idx.editions[a][b] != want {
				t.Fatalf("%s vs %s: %d aligned, want match %t", a.id, b.id, matches, want)
			}
		}
	}
}

func TestWorkEditionRefreshSplitAndRejoin(t *testing.T) {
	s, lib, root, a, b := recommendationFixture(t)
	for i := 0; i < 4; i++ {
		workFixture(t, root, fmt.Sprintf("sample-%d.cbz", i))
	}
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	for i := range lib.books {
		book := &lib.books[i]
		book.Title = "Another"
		book.Writer = "B"
		book.Pages = 40
		if book.ID == a || book.ID == b {
			book.Title = "Orbit"
			book.Writer = "A"
		}
	}
	ctx := context.Background()
	var cache workCache
	var calls atomic.Int32
	preview := func(_ context.Context, book Book, page int) ([]byte, error) {
		calls.Add(1)
		return workImage(27*page, 4, false), nil
	}
	idx := &s.recommendations
	pass := func(want bool) {
		t.Helper()
		if err := s.WarmRecommendations(ctx, lib); err != nil {
			t.Fatal(err)
		}
		if err := s.matchWorks(ctx, lib, testWorkPages(preview), &cache); err != nil {
			t.Fatal(err)
		}
		if idx.editions[idx.books[a]][idx.books[b]] != want {
			t.Fatal("stale edition relation")
		}
		for _, book := range idx.books {
			if book.writer == "B" && len(idx.editions[book]) != 3 {
				t.Fatal("unrelated family changed")
			}
		}
	}
	pass(true)
	calls.Store(0)
	change := func(name string) {
		lib.books[lib.byID[a]].Writer = name
		idx.enqueue(a, false)
	}
	change("Other")
	pass(false)
	if calls.Load() != 0 {
		t.Fatal("resampled unchanged books")
	}
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM work_prints WHERE book_id IN (?,?) AND first_page>1", a, b).Scan(&count); err != nil || count != 0 {
		t.Fatal("obsolete evidence", count, err)
	}
	change("A")
	pass(true)
	if calls.Load() != 50 {
		t.Fatal("expected to resample only the retired non-opening windows", calls.Load())
	}
}

func TestWorkIdenticalCopiesNeedNoInteriorPages(t *testing.T) {
	ctx := context.Background()
	var store Tags
	idx := &store.recommendations
	var books []*indexedBook
	for i := range 4 {
		b := indexRecommendation(recommendationInput{id: fmt.Sprint(i), title: "Moon", digest: "identical", pages: 1500}, nil)
		books = append(books, b)
	}
	if err := idx.publish(ctx, books, nil, true); err != nil {
		t.Fatal(err)
	}
	var failed, calls atomic.Int64
	read := windowReader{sample: func(b *indexedBook, first int) (*workPrint, error) { calls.Add(1); return new(workPrint), nil }}
	if err := store.matchEditions(ctx, idx.matchRevision, &workCache{windows: editionSamples{}}, map[workWindow]bool{}, read, &failed); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatalf("decoded %d redundant windows", calls.Load())
	}
}

func TestWorkOverlappingSamples(t *testing.T) {
	s, lib, _, a, b := recommendationFixture(t)
	for i := range lib.books {
		lib.books[i].Title = "Orbit"
		lib.books[i].Pages = 22
	}
	ctx := context.Background()
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int64
	preview := testWorkPages(func(_ context.Context, book Book, page int) ([]byte, error) {
		reads.Add(1)
		return workImage(33*page, 4, false), nil
	})
	var cache workCache
	if err := s.matchWorks(ctx, lib, preview, &cache); err != nil {
		t.Fatal(err)
	}
	idx := &s.recommendations
	if !idx.editions[idx.books[a]][idx.books[b]] || reads.Load() != 44 {
		t.Fatalf("expected a verified pair with one decode per page, got %d reads", reads.Load())
	}
}

// The final seven pages recur in several unrelated collections. An extra
// chapter of the same length must remain visible, even with identical ads.
func TestWorkEditionTrailingPages(t *testing.T) {
	ctx := context.Background()
	store, err := OpenTags(t.TempDir() + "/catalog.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	idx := &store.recommendations
	var books []*indexedBook
	add := func(id, title string, n int) *indexedBook {
		b := indexRecommendation(recommendationInput{id: id, title: title, pages: n}, nil)
		books = append(books, b)
		return b
	}
	a := add("plain", "Orbit", 31)
	b := add("translated", "Orbit", 36)
	extra := add("extra", "Orbit", 38)
	distinct := add("different", "Orbit", 36)
	duplicate := add("repeat", "Orbit", 38)
	for _, title := range []string{"Moon", "Earth", "Venus"} {
		add(title+"1", title, 36)
		add(title+"2", title, 36)
	}
	cache := workCache{windows: editionSamples{}}
	var reads, failed atomic.Int64
	read := windowReader{sample: func(book *indexedBook, first int) (*workPrint, error) {
		reads.Add(1)
		var result workPrint
		for i := range result {
			page := first + i
			key := page
			switch book {
			case a, extra, duplicate:
				if book == duplicate && page > 31 {
					key = 2001
				} else if page == 1 || page == 26 || page > 31 {
					key += 1000
				} else if page > 26 {
					key -= 2
				} else {
					key--
				}
			default:
				if page > 29 {
					key = 2000 + page - 29
					if book == b && page == 34 {
						key += 500
					}
				} else if book != b && (book != distinct || page > 19) {
					key += 3000
				}
			}
			rng := rand.New(rand.NewPCG(uint64(key), 5))
			for j := range result[i] {
				result[i][j] = byte(rng.Uint32())
			}
			if book == b && page > 29 {
				result[i][0] ^= 0x0f // Slightly different compression.
			}
		}
		return &result, nil
	}}
	check := func(count int, want bool) {
		t.Helper()
		if err := idx.publish(ctx, books[:count], nil, true); err != nil {
			t.Fatal(err)
		}
		if err := store.matchEditions(ctx, idx.matchRevision, &cache, map[workWindow]bool{}, read, &failed); err != nil {
			t.Fatal(err)
		}
		if got := idx.editions[a][b]; got != want {
			t.Errorf("with %d books: got %v, want %v", count, got, want)
		}
		if idx.editions[a][extra] || want && idx.editions[b][distinct] || idx.editions[a][duplicate] {
			t.Error("new ending, unique chapter or repeated page was discarded")
		}
	}
	check(len(books)-2, false)
	check(len(books), true)
	reads.Store(0)
	check(len(books), true)
	if reads.Load() != 0 {
		t.Fatal("warm pass decoded unchanged pages")
	}
	check(len(books)-2, false)
}

// After discounting shared credits, the last ten pages can consist of
// just two distinct scenes. Only extend both windows if both scenes agree.
func TestWorkEditionSparseEnding(t *testing.T) {
	a, b := &indexedBook{}, &indexedBook{}
	a.pages, b.pages = 150, 150
	p := editionPair{a: a, b: b, lastA: 146, lastB: 146, head: 8}
	for _, same := range []bool{true, false} {
		s := editionSamples{}
		for _, book := range []*indexedBook{a, b} {
			for _, first := range []int{33, 38, 127, 132, 137, 142} {
				block := new(workPrint)
				for i := range block {
					key := first + i
					if key >= 137 {
						key = 137 + (key-137)/5
						if book == b && !same {
							key += 1000
						}
					}
					rng := rand.New(rand.NewPCG(uint64(key), 111))
					for j := range block[i] {
						block[i][j] = byte(rng.Uint32())
					}
				}
				s[workWindow{book, first}] = block
			}
		}
		if got := s.sameContent(p); got != same {
			t.Errorf("same ending %v: got %v", same, got)
		}
	}
}
