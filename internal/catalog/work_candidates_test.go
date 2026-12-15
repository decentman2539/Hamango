package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync/atomic"
	"testing"

	obs "mangagopher/internal/observability"
)

// Check the candidate set against exhaustive alignment, including the
// 20/21 crossover and long books where only one end can supply evidence.
func TestWorkCandidateRecall(t *testing.T) {
	rng := rand.New(rand.NewPCG(41, 154))
	var base [30]pagePrint
	var books []*indexedBook
	var edges []editionEdges
	for index, n := range []int{4, 6, 12, 15, 16, 18, 19, 19, 20, 21, 25, 26, 27, 30, 39, 40, 41, 42, 60, 100, 100, 100} {
		if index%2 == 0 {
			for i := range base {
				for j := range base[i] {
					base[i][j] = byte(rng.Uint32())
				}
			}
		}
		for variant := 0; variant < 12; variant++ {
			b := new(indexedBook)
			b.pages = n
			books = append(books, b)
			sequence := func(start, count int) []pagePrint {
				var out []pagePrint
				for i := 0; i < count; i++ {
					pos := start + i
					p := base[pos]
					switch variant {
					case 1, 2, 3, 4:
						for _, bit := range rng.Perm(256)[:39+variant] {
							p[bit/8] ^= 1 << (bit % 8)
						}
					case 5, 6:
						p = base[(pos+variant-4)%len(base)]
					case 7:
						if i%5 == 0 {
							continue
						}
					case 8, 9:
						if start == 0 && variant == 8 || start != 0 && variant == 9 {
							continue
						}
					case 10:
						if i < 5 {
							p = base[29-i]
						}
					case 11:
						for j := range p {
							p[j] = byte(rng.Uint32())
						}
					}
					out = append(out, p)
				}
				return out
			}
			var e editionEdges
			if n <= 26 {
				e.whole = sequence(0, n)
			}
			if n > 20 {
				e.head = sequence(0, 10)
				e.tail = sequence(10, 10)
			}
			edges = append(edges, e)
		}
	}
	filter := editionCandidates(books, edges, int64(len(books)*(len(books)-1)/2), func() bool { return false })
	if filter == nil {
		t.Fatal("unexpected fallback")
	}
	skipped, required := 0, 0
	for i, a := range books {
		end := i + 1
		for end < len(books) && plausible(a, books[end]) {
			end++
		}
		found := filter[i]
		for j := i + 1; j < end; j++ {
			b := books[j]
			pair := editionPair{a: a, b: b}
			var want bool
			if a.pages <= 20 {
				count := orderedMatches(edges[i].whole, edges[j].whole)
				want = count >= 4 && 3*count >= 2*b.pages
			} else {
				want = pair.promising(edges[i], edges[j])
			}
			if want {
				required++
			}
			if !slices.Contains(found, j) {
				skipped++
				if want {
					t.Fatalf("lost %d (%d pages) vs %d (%d pages)", i, a.pages, j, b.pages)
				}
			}
		}
		if !slices.IsSorted(found) || len(slices.Compact(found)) != len(found) || len(found) > 0 && (found[0] <= i || found[len(found)-1] >= end) {
			t.Fatalf("bad candidates %d..%d %v", i+1, end, found)
		}
	}
	if skipped == 0 || required == 0 {
		t.Fatal("insufficient coverage", skipped, required)
	}
}

// No band of the translated copy matches exactly. The first 42 changes
// leave twenty bands at distance two and the last two at distance one.
// A common advertisement in the middle forces the dense fallback.
func TestWorkCandidatePublication(t *testing.T) {
	const n = 600
	const pairs = n * (n - 1) / 2
	for _, advert := range []bool{false, true} {
		var store Tags
		idx := &store.recommendations
		ctx := context.Background()
		samples := editionSamples{}
		books := make([]*indexedBook, n)
		for i := range books {
			b := indexRecommendation(recommendationInput{id: fmt.Sprintf("edition-%04d", i), title: "Orbit", pages: 20}, nil)
			books[i] = b
			for first := 1; first <= 20; first += 5 {
				block := new(workPrint)
				for j := range block {
					page := first + j
					source := i
					if i == n-1 {
						source = 0
					}
					if page <= 3 || advert && page == 10 {
						source = n
					}
					rng := rand.New(rand.NewPCG(uint64(source), uint64(page)))
					for k := range block[j] {
						block[j][k] = byte(rng.Uint32())
					}
					if i == n-1 && source == 0 {
						for bit := range 42 {
							block[j][bit/8] ^= 1 << (bit % 8)
						}
					}
				}
				samples[workWindow{b, first}] = block
			}
		}
		if err := idx.publish(ctx, books, nil, true); err != nil {
			t.Fatal(err)
		}
		var log bytes.Buffer
		stop := obs.Start(&log, "info")
		err := store.matchEditions(ctx, idx.matchRevision, &workCache{windows: samples}, map[workWindow]bool{}, windowReader{}, new(atomic.Int64))
		stop()
		if err != nil {
			t.Fatal(err)
		}
		if len(idx.editions) != 2 || !idx.editions[books[0]][books[n-1]] {
			t.Fatal("wrong direct evidence", advert, len(idx.editions))
		}
		var fields map[string]any
		if err := json.Unmarshal(log.Bytes(), &fields); err != nil {
			t.Fatal(err)
		}
		wantPruned, wantFilter := float64(pairs-1), float64(1)
		if advert {
			wantPruned, wantFilter = 0, 0
		}
		if fields["msg"] != "index.work_editions" || fields["pairs"] != float64(pairs) || fields["pruned_pairs"] != wantPruned || fields["filtered_families"] != wantFilter || fields["filter_fallbacks"] != 1-wantFilter || fields["matches"] != float64(1) || fields["published"] != true {
			t.Fatalf("advert %v, unexpected summary %v", advert, fields)
		}
	}
}
