package catalog

import (
	"path/filepath"
	"strconv"
	"testing"
)

func BenchmarkLongSeriesDetail(b *testing.B) {
	store, err := OpenTags(filepath.Join(b.TempDir(), "db"))
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	if _, err := store.db.Exec(shelfSchema); err != nil {
		b.Fatal(err)
	}
	_, err = store.db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<10000)
 INSERT INTO shelf SELECT cast(i AS TEXT),1,'Moon',cast(i AS TEXT),'',1,'' FROM n`)
	if err != nil {
		b.Fatal(err)
	}
	for _, position := range []int{1, 5000, 10000} {
		b.Run(strconv.Itoa(position), func(b *testing.B) {
			book := Book{ID: strconv.Itoa(position), LibraryID: 1, Series: "Moon"}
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
