package catalog

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"hamango/internal/reader"
)

// BenchmarkShelf50k measures one warm paginated query including its count.
func BenchmarkShelf50k(b *testing.B) {
	store, err := OpenTags(filepath.Join(b.TempDir(), "catalog.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	if _, err := store.db.Exec(shelfSchema); err != nil {
		b.Fatal(err)
	}
	if _, err := reader.New(store.db); err != nil {
		b.Fatal(err)
	}
	tx, err := store.db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	defer tx.Rollback()
	for i := 0; i < 50000; i++ {
		id := fmt.Sprintf("%05d", i)
		book := Book{ID: id, LibraryID: testLibrary, Series: fmt.Sprintf("Series %04d", i%3000)}
		book.Title = "Volume " + id
		if err := indexBook(tx, book); err != nil {
			b.Fatal(err)
		}
		tags := []string{fmt.Sprintf("t%05d", i%14000)}
		if i%2 == 0 {
			tags = append(tags, "A")
		}
		if i%3 == 0 {
			tags = append(tags, "B")
		}
		for _, tag := range tags {
			if _, err := tx.Exec("INSERT INTO book_tags VALUES(?,?)", id, tag); err != nil {
				b.Fatal(err)
			}
		}
	}
	for i := 0; i < 3000; i++ {
		if _, err := tx.Exec(`INSERT INTO series_metadata(library_id,series,summary,publisher,language,status,alternate_titles,total_book_count)
VALUES('A0000001',?,'','','','',json_array(?,?),17)`, fmt.Sprintf("Series %04d", i), fmt.Sprintf("Alias %04d", i), fmt.Sprintf("別名 %04d", i)); err != nil {
			b.Fatal(err)
		}
	}
	for i := range 32 {
		id := fmt.Sprintf("small-%02d", i)
		book := Book{ID: id, LibraryID: testOtherLibrary, Series: "Series 0001"}
		book.Title = "Volume " + id
		if err := indexBook(tx, book); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	b.Run("volume-source", func(b *testing.B) {
		if _, err := store.db.Exec(`INSERT INTO volume_identity(id,library_id,source,digest)
 SELECT id,library_id,series || '/' || id || '.cbz','' FROM shelf`); err != nil {
			b.Fatal(err)
		}
		for _, sample := range []struct {
			name    string
			n       int
			exclude []string
		}{{"1", 1, nil}, {"24", 24, nil}, {"24-exclude", 24, []string{"missing"}}} {
			b.Run(sample.name, func(b *testing.B) {
				n := sample.n
				q := ShelfFilter{Libraries: []string{testLibrary}, Limit: 24, ExcludedTags: sample.exclude}
				for i := 50000 - n; i < 50000; i++ {
					q.Sources = append(q.Sources, fmt.Sprintf("Series %04d/%05d.cbz", i%3000, i))
				}
				if _, err := store.Shelf(context.Background(), q); err != nil {
					b.Fatal(err)
				}
				b.ResetTimer()
				for range b.N {
					page, err := store.Shelf(context.Background(), q)
					if err != nil || page.Total != n || len(page.Items) != n {
						b.Fatalf("total %d, rows %d, error %v", page.Total, len(page.Items), err)
					}
				}
			})
		}
	})
	b.Run("age-rating-options", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			options, err := store.ShelfAgeRatings(context.Background(), []string{testLibrary}, "")
			if err != nil || len(options) != 1 || options[0] != "unrated" {
				b.Fatalf("unexpected age ratings: %v, %v", options, err)
			}
		}
	})
	for _, sample := range []struct {
		name   string
		filter ShelfFilter
		total  int
	}{
		{"series-unfiltered", ShelfFilter{Libraries: []string{testLibrary}, Limit: 24}, 3000},
		{"series-mixed", ShelfFilter{Libraries: []string{testLibrary}, Limit: 24, Mixed: true, IncludeProgress: true, UserID: 1}, 3000},
		{"series-mixed-initial", ShelfFilter{Libraries: []string{testLibrary}, Limit: 24, Offset: 2976, Sort: "name-desc", Initial: "S", Mixed: true, IncludeProgress: true, UserID: 1}, 3000},
		{"series-complete", ShelfFilter{Libraries: []string{testLibrary}, Limit: 24, Complete: "true"}, 2000},
		{"series-incomplete", ShelfFilter{Libraries: []string{testLibrary}, Limit: 24, Complete: "false"}, 1000},
		{"series-filtered", ShelfFilter{Libraries: []string{testLibrary}, Limit: 24, Offset: 240, Sort: "name-desc", Tags: []string{"A", "B"}}, 500},
	} {
		b.Run(sample.name, func(b *testing.B) {
			filter := sample.filter
			for i := 0; i < b.N; i++ {
				page, err := store.FilteredSeriesPage(context.Background(), filter)
				if err != nil || page.Total != sample.total || len(page.Items) != 24 {
					b.Fatalf("total %d, rows %d, error %v", page.Total, len(page.Items), err)
				}
				if filter.Mixed && (page.MixedTotals == nil || page.SeriesTotal != sample.total || page.BookTotal != 0) {
					b.Fatalf("mixed totals %+v", page.MixedTotals)
				}
			}
		})
	}
	b.Run("volume-by-series-alias", func(b *testing.B) {
		filter := ShelfFilter{Libraries: []string{testLibrary}, Search: "別名 0001", Limit: 24}
		for i := 0; i < b.N; i++ {
			page, err := store.Shelf(context.Background(), filter)
			if err != nil || page.Total != 17 || len(page.Items) != 17 || page.Items[0].Series != "Series 0001" {
				b.Fatalf("total %d, rows %d, error %v", page.Total, len(page.Items), err)
			}
		}
	})
	for _, sample := range []struct {
		name      string
		libraries []string
		search    string
		total     int
	}{
		{"volume-search-broad", []string{testLibrary}, "Volume", 50000},
		{"volume-search-small-library", []string{testOtherLibrary}, "Volume", 32},
		{"volume-search-alias-outside-library", []string{testOtherLibrary}, "別名 0001", 0},
	} {
		b.Run(sample.name, func(b *testing.B) {
			filter := ShelfFilter{Libraries: sample.libraries, Search: sample.search, Limit: 24}
			for range b.N {
				page, err := store.Shelf(context.Background(), filter)
				if err != nil || page.Total != sample.total || len(page.Items) != min(sample.total, filter.Limit) {
					b.Fatalf("total %d, rows %d, error %v", page.Total, len(page.Items), err)
				}
			}
		})
	}
	b.Run("title-deep", func(b *testing.B) {
		q := ShelfFilter{Libraries: []string{testLibrary}, Sort: "title", Limit: 24, Offset: 48000}
		for i := 0; i < b.N; i++ {
			page, err := store.Shelf(context.Background(), q)
			if err != nil || page.Total != 50000 || len(page.Items) != 24 || page.Items[0].ID != "48000" || page.Items[23].ID != "48023" {
				b.Fatalf("unexpected title page: %+v, %v", page, err)
			}
		}
	})
	b.Run("tag-search", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			page, err := store.ShelfTags(context.Background(), []string{testLibrary}, "", "013", "", 24)
			if err != nil || len(page.Items) != 24 || !page.HasMore {
				b.Fatalf("tags %+v, %v", page, err)
			}
		}
	})
	for _, sample := range []struct {
		name   string
		tags   []string
		total  int
		offset int
	}{
		{"common", []string{"A", "B"}, 8334, 0}, {"rare", []string{"A", "t00002"}, 4, 0}, {"empty", []string{"B", "missing"}, 0, 0},
		{"past-end", []string{"A", "B"}, 8334, 8352},
		{"single-common", []string{"A"}, 25000, 0}, {"single-rare", []string{"t00002"}, 4, 0},
	} {
		b.Run(sample.name, func(b *testing.B) {
			q := ShelfFilter{Libraries: []string{testLibrary}, Tags: sample.tags, Limit: 24, Offset: sample.offset}
			for i := 0; i < b.N; i++ {
				page, err := store.Shelf(context.Background(), q)
				if err != nil || page.Total != sample.total || len(page.Items) != min(24, max(0, sample.total-sample.offset)) {
					b.Fatalf("total %d, rows %d, error %v", page.Total, len(page.Items), err)
				}
			}
		})
	}
}
