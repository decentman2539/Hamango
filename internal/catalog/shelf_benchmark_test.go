package catalog

import (
	"fmt"
	"path/filepath"
	"testing"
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
	tx, err := store.db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	defer tx.Rollback()
	for i := 0; i < 50000; i++ {
		id := fmt.Sprintf("%05d", i)
		book := Book{ID: id, LibraryID: 1, Series: fmt.Sprintf("Series %04d", i%3000)}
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
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	b.Run("title-deep", func(b *testing.B) {
		q := ShelfFilter{Libraries: []int64{1}, Sort: "title", Limit: 24, Offset: 48000}
		for i := 0; i < b.N; i++ {
			page, err := store.Shelf(q)
			if err != nil || page.Total != 50000 || len(page.Items) != 24 || page.Items[0].ID != "48000" || page.Items[23].ID != "48023" {
				b.Fatalf("unexpected title page: %+v, %v", page, err)
			}
		}
	})
	b.Run("tag-search", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			page, err := store.ShelfTags([]int64{1}, "013", "", 24)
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
			q := ShelfFilter{Libraries: []int64{1}, Tags: sample.tags, Limit: 24, Offset: sample.offset}
			for i := 0; i < b.N; i++ {
				page, err := store.Shelf(q)
				if err != nil || page.Total != sample.total || len(page.Items) != min(24, max(0, sample.total-sample.offset)) {
					b.Fatalf("total %d, rows %d, error %v", page.Total, len(page.Items), err)
				}
			}
		})
	}
}
