package catalog

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"mangagopher/internal/reader"
)

// Each volume has two very popular tags plus two more selective ones. Use
// full-length IDs and include the final progress lookup in both warm cases.
func BenchmarkRecommendations50k(b *testing.B) {
	store, err := OpenTags(filepath.Join(b.TempDir(), "catalog.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	if _, err := reader.New(store.db); err != nil {
		b.Fatal(err)
	}
	if _, err := store.db.Exec(shelfSchema + `
 WITH RECURSIVE n(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM n WHERE i<49999)
 INSERT INTO shelf(id,library_id,series,title,search,pages,modified)
 SELECT printf('%064x',i),'A0000001','',CASE WHEN i<10 THEN '星の航海'||i
 WHEN i=10 THEN '独立短篇' ELSE printf('南方物语%05d',i) END,'',100,'' FROM n;
 INSERT INTO book_tags SELECT id,'女性:星' FROM shelf;
 INSERT INTO book_tags SELECT id,'男性:月' FROM shelf;
 INSERT INTO book_tags SELECT id,'女性:'||substr(id,-2) FROM shelf;
 INSERT INTO book_tags SELECT id,'男性:'||substr(id,-3) FROM shelf;`); err != nil {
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
	ctx := context.Background()
	b.Run("build", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			cold := Tags{db: store.db}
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
	}{{"title", 0}, {"tags", 10}} {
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
