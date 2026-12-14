package catalog

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"

	"mangagopher/internal/reader"
)

func longSeriesStore(b *testing.B) *Tags {
	b.Helper()
	store, err := OpenTags(filepath.Join(b.TempDir(), "db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { store.Close() })
	if _, err := store.db.Exec(shelfSchema); err != nil {
		b.Fatal(err)
	}
	_, err = store.db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<10000)
 INSERT INTO shelf(id,library_id,series,title,search,pages,modified) SELECT cast(i AS TEXT),'A0000001','Moon',cast(i AS TEXT),'',1,'' FROM n`)
	if err != nil {
		b.Fatal(err)
	}
	return store
}

func BenchmarkLongSeriesReading(b *testing.B) {
	store := longSeriesStore(b)
	if _, err := reader.New(store.db); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		entry, err := store.SeriesReading(SeriesRef{testLibrary, "Moon"}, 1)
		if err != nil || entry.BookID != "1" || entry.Total != 10000 || entry.Completed != 0 {
			b.Fatal(entry, err)
		}
	}
}

func BenchmarkLongSeriesDetail(b *testing.B) {
	store := longSeriesStore(b)
	if err := store.WarmTagIndex(context.Background()); err != nil {
		b.Fatal(err)
	}
	for _, position := range []int{1, 5000, 10000} {
		b.Run(strconv.Itoa(position), func(b *testing.B) {
			book := Book{ID: strconv.Itoa(position), LibraryID: testLibrary, Series: "Moon"}
			previous, next := "", ""
			if position > 1 {
				previous = strconv.Itoa(position - 1)
			}
			if position < 10000 {
				next = strconv.Itoa(position + 1)
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				detail, err := store.Detail(book)
				if err != nil || detail.Position != position || detail.Previous != previous || detail.Next != next {
					b.Fatal(detail, err)
				}
			}
		})
	}
}

func BenchmarkLongReadListNavigation(b *testing.B) {
	store := longSeriesStore(b)
	lists, err := NewReadLists(store.db)
	if err != nil {
		b.Fatal(err)
	}
	list := ReadList{Name: "Reverse"}
	for i := 10000; i >= 1; i-- {
		list.Books = append(list.Books, strconv.Itoa(i))
	}
	if err := lists.Save(&list); err != nil {
		b.Fatal(err)
	}
	for _, index := range []int{0, 4999, 9999} {
		b.Run(strconv.Itoa(index+1), func(b *testing.B) {
			var previous, next string
			if index > 0 {
				previous = list.Books[index-1]
			}
			if index+1 < len(list.Books) {
				next = list.Books[index+1]
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				nav, err := lists.Navigation(list.ID, list.Books[index], []string{testLibrary})
				if err != nil || nav.Previous != previous || nav.Next != next {
					b.Fatal(nav, err)
				}
			}
		})
	}
}
