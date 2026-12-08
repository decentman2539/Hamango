package catalog

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
)

func BenchmarkReadListSummaries(b *testing.B) {
	for _, listCount := range []int{1, 1000} {
		b.Run(fmt.Sprintf("%d-lists", listCount), func(b *testing.B) {
			db, err := OpenDatabase(filepath.Join(b.TempDir(), "catalog"))
			if err != nil {
				b.Fatal(err)
			}
			defer db.Close()
			lists, err := NewReadLists(db)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := db.Exec(shelfSchema); err != nil {
				b.Fatal(err)
			}
			var books []string
			for i := 0; i < 64; i++ {
				id := fmt.Sprint(i)
				books = append(books, id)
				if _, err := db.Exec("INSERT INTO shelf VALUES (?,?,'','','',1,'')", id, i%2+1); err != nil {
					b.Fatal(err)
				}
			}
			raw, err := json.Marshal(books)
			if err != nil {
				b.Fatal(err)
			}
			tx, err := db.Begin()
			if err != nil {
				b.Fatal(err)
			}
			defer tx.Rollback()
			for i := 1; i <= listCount; i++ {
				if _, err := tx.Exec("INSERT INTO readlists VALUES (?,1,?,?)", i, fmt.Sprintf("List %04d", i), string(raw)); err != nil {
					b.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			for _, query := range []struct {
				name string
				id   int64
				rows int
			}{{"detail", int64(listCount), 1}, {"directory", 0, listCount}} {
				b.Run(query.name, func(b *testing.B) {
					for i := 0; i < b.N; i++ {
						rows, err := lists.Summaries(query.id, false, []int64{1})
						if err != nil || len(rows) != query.rows || rows[0].Count != 32 {
							b.Fatal(len(rows), err)
						}
					}
				})
			}
		})
	}
}
