package catalog

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"hamango/internal/reader"
)

// Each volume has two very popular tags plus two more selective ones. Use
// full-length IDs and include the final progress lookup in both warm cases.
func recommendationSamples(b testing.TB, count int) (*Tags, *Library) {
	b.Helper()
	store, err := OpenTags(filepath.Join(b.TempDir(), "catalog.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { store.Close() })
	if _, err := reader.New(store.db); err != nil {
		b.Fatal(err)
	}
	if _, err := store.db.Exec(shelfSchema+`
 WITH RECURSIVE n(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM n WHERE i+1<?)
 INSERT INTO shelf(id,library_id,series,title,search,pages,modified)
 SELECT printf('%064x',i),'A0000001','',CASE WHEN i<10 THEN '星の航海'||i
 WHEN i=10 THEN '独立短篇' ELSE printf('南方物语%05d',i) END,'',100,'' FROM n;
 INSERT INTO book_tags SELECT id,'女性:星' FROM shelf;
 INSERT INTO book_tags SELECT id,'男性:月' FROM shelf;
 INSERT INTO book_tags SELECT id,'女性:'||substr(id,-2) FROM shelf;
 INSERT INTO book_tags SELECT id,'男性:'||substr(id,-3) FROM shelf;`, count); err != nil {
		b.Fatal(err)
	}
	lib := &Library{byID: make(map[string]int), bookRevision: 1}
	rows, err := store.db.Query("SELECT id,library_id,title FROM shelf")
	if err != nil {
		b.Fatal(err)
	}
	for rows.Next() {
		var book Book
		if err := rows.Scan(&book.ID, &book.LibraryID, &book.Title); err != nil {
			b.Fatal(err)
		}
		lib.byID[book.ID] = len(lib.books)
		lib.books = append(lib.books, book)
	}
	if err := rows.Err(); err != nil {
		b.Fatal(err)
	}
	if len(lib.books) != count {
		b.Fatalf("got %d books, want %d", len(lib.books), count)
	}
	return store, lib
}

func TestRecommendationBatchOrder(t *testing.T) {
	store, lib := recommendationSamples(t, 2051)
	ctx := context.Background()
	if err := store.WarmTagIndex(ctx); err != nil {
		t.Fatal(err)
	}
	// One source has not reached the tag snapshot yet. Its neighbors must
	// retain both their original slots and their own labels.
	delete(lib.byID, lib.books[1024].ID)
	lib.books[1024].ID = "new"
	lib.byID["new"] = 1024
	if err := store.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	for slot, book := range lib.books {
		b := store.recommendations.books[book.ID]
		if b == nil || b.slot != slot {
			t.Fatalf("missing or reordered slot %d", slot)
		}
		if book.ID == "new" {
			if b.sharedLabels || len(b.labels) != 0 {
				t.Fatal("source missing from snapshot inherited tags")
			}
		} else if !b.sharedLabels || !slices.Contains(b.tags, "male:"+book.ID[len(book.ID)-3:]) {
			t.Fatalf("wrong tags for slot %d: %v", slot, b.tags)
		}
	}
}

func BenchmarkRecommendations50k(b *testing.B) {
	store, lib := recommendationSamples(b, 50000)
	ctx := context.Background()
	b.Run("build", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			cold := Tags{db: store.db, reads: store.reads}
			if err := cold.WarmRecommendations(ctx, lib); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("after-tags", func(b *testing.B) {
		if err := store.WarmTagIndex(ctx); err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			cold := Tags{db: store.db, reads: store.reads}
			cold.filter.Store(store.filter.Load())
			if err := cold.WarmRecommendations(ctx, lib); err != nil {
				b.Fatal(err)
			}
		}
	})
	if err := store.WarmRecommendations(ctx, lib); err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		reason string
		source int
	}{{"series", 0}, {"tags", 10}} {
		b.Run(tc.reason, func(b *testing.B) {
			id := fmt.Sprintf("%064x", tc.source)
			for i := 0; i < b.N; i++ {
				result, err := store.Recommendations(ctx, lib, id, 1, func(string) bool { return true }, 8)
				if err != nil || len(result) != 8 || result[7].Reason != tc.reason {
					b.Fatalf("got %v, %v", result, err)
				}
			}
		})
	}
}

func BenchmarkRecommendationRefresh(b *testing.B) {
	for _, n := range []int{10000, 25000, 50000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			s, lib := recommendationSamples(b, n)
			ctx := context.Background()
			if err := s.WarmRecommendations(ctx, lib); err != nil {
				b.Fatal(err)
			}
			b.Run("number", func(b *testing.B) {
				for range b.N {
					// Sub-benchmarks can reuse the same store across calibration runs.
					number := fmt.Sprint(lib.bookRevision)
					for i := range lib.books {
						lib.books[i].Number = number
					}
					lib.bookRevision++
					if err := s.WarmRecommendations(ctx, lib); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("reloadTags", func(b *testing.B) {
				for range b.N {
					for i := range lib.books {
						s.recommendations.invalidate(lib.books[i].ID)
					}
					if err := s.WarmRecommendations(ctx, lib); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}
