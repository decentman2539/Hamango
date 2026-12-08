package catalog

import (
	"fmt"
	"path/filepath"
	"testing"
)

// Measure the database commit for an added empty library with an existing shelf.
func BenchmarkCommitAddedLibrary50k(b *testing.B) {
	db, err := OpenDatabase(filepath.Join(b.TempDir(), "benchmark.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(b.TempDir(), db)
	if err != nil {
		b.Fatal(err)
	}
	for i := range 50000 {
		id := fmt.Sprint(i)
		lib.byID[id] = i
		lib.books = append(lib.books, Book{ID: id, Added: 1, LibraryID: 1})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		name := fmt.Sprint(i)
		source := Source{ID: int64(i + 2), Name: name, Path: "/benchmark/" + name}
		if err := lib.recordDiscoveries(lib.books, lib.byID, &source); err != nil {
			b.Fatal(err)
		}
	}
}
