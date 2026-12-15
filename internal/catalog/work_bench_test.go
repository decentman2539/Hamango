package catalog

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync/atomic"
	"testing"
)

// Adversarial input for the length gate: all titles and lengths agree, but
// the books contain unrelated pages. The samples are already in memory.
func BenchmarkWorkDenseEditions(b *testing.B) {
	for _, pages := range []int{20, 100} {
		for _, n := range []int{128, 1024, 4096} {
			b.Run(fmt.Sprintf("%dpages/%d", pages, n), func(b *testing.B) {
				ctx := context.Background()
				var store Tags
				idx := &store.recommendations
				samples := editionSamples{}
				rng := rand.New(rand.NewPCG(17, 45))
				books := make([]*indexedBook, n)
				for i := range books {
					item := indexRecommendation(recommendationInput{id: fmt.Sprint(i), title: "Orbit", pages: pages}, nil)
					books[i] = item
					for _, first := range []int{1, 6, pages - 9, pages - 4} {
						p := new(workPrint)
						for k := range p {
							for j := range p[k] {
								p[k][j] = byte(rng.Uint32())
							}
						}
						samples[workWindow{item, first}] = p
					}
				}
				if err := idx.publish(ctx, books, nil, true); err != nil {
					b.Fatal(err)
				}
				var failed atomic.Int64
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					if err := store.matchEditions(ctx, idx.matchRevision, &workCache{windows: samples}, map[workWindow]bool{}, windowReader{}, &failed); err != nil {
						b.Fatal(err)
					}
					if len(idx.editions) != 0 {
						b.Fatal("unrelated pages were merged")
					}
				}
			})
		}
	}
}

func BenchmarkWorkList50k(b *testing.B) {
	ctx := context.Background()
	var store Tags
	lib := &Library{byID: map[string]int{}}
	idx := &store.recommendations
	idx.library = lib
	var books []*indexedBook
	for i := range 50000 {
		id := fmt.Sprintf("%064x", i)
		title := fmt.Sprintf("Catalog %05d Orbit %d", i/5, i%5+1)
		lib.byID[id] = i
		lib.books = append(lib.books, Book{ID: id, LibraryID: "A0000001"})
		books = append(books, indexRecommendation(recommendationInput{id: id, title: title, library: "A0000001"}, []string{"artist:A", fmt.Sprintf("tag:%d", i%7)}))
	}
	if err := idx.publish(ctx, books, nil, true); err != nil {
		b.Fatal(err)
	}
	b.Run("cold", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			idx.workLists = nil
			_, total, err := store.WorkSeriesPage(ctx, lib, func(string) bool { return true }, CollectionFilter{}, 0, 24)
			if err != nil || total != 10000 {
				b.Fatal(total, err)
			}
		}
	})
	for _, q := range []CollectionFilter{{}, {Query: "0001", Tags: []string{"tag:1", "artist:A"}}} {
		name := "page"
		if q.Query != "" {
			name = "mixed"
		}
		b.Run(name, func(b *testing.B) {
			for i := -1; i < b.N; i++ {
				if i == 0 {
					b.ReportAllocs()
					b.ResetTimer()
				}
				_, total, err := store.WorkSeriesPage(ctx, lib, func(string) bool { return true }, q, 0, 24)
				if err != nil || total == 0 || q.Query == "" && total != 10000 {
					b.Fatal(total, err)
				}
			}
		})
	}
}
