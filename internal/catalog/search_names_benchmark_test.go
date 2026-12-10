package catalog

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

func BenchmarkReadListNameSearch(b *testing.B) {
	db, err := OpenDatabase(filepath.Join(b.TempDir(), "catalog.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	store, err := NewReadLists(db)
	if err != nil {
		b.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	for i := 5000; i > 0; i-- {
		_, err = tx.Exec("INSERT INTO readlists(revision,name,books) VALUES(1,?,'[]')", fmt.Sprintf("漫画 %05d", i))
		if err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		matches, err := store.SearchNames(context.Background(), "漫画", nil, true, 24)
		if err != nil || len(matches) != 25 || matches[0].Name != "漫画 00025" || matches[24].Name != "漫画 00049" {
			b.Fatalf("invalid second page: %v, %v", matches, err)
		}
	}
}
