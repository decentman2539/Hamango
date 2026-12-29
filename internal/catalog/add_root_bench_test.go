package catalog

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Measure registration independent of the number of books already published.
func BenchmarkCommitAddedLibrary50k(b *testing.B) {
	lib := libraryWith50kBooks(b)
	dir := b.TempDir()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		source, _, err := lib.RegisterLibrary(nil, "extra", dir, true, false)
		if err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		if _, err := lib.db.Exec("DELETE FROM library_roots WHERE id=?", source.ID); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
	}
}

func libraryWith50kBooks(b *testing.B) *Library {
	b.Helper()
	db, err := OpenDatabase(filepath.Join(b.TempDir(), "benchmark.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })
	lib, err := Load(b.TempDir(), db)
	if err != nil {
		b.Fatal(err)
	}
	books := make([]Book, 50000)
	byID := make(map[string]int, len(books))
	for i := range books {
		id := fmt.Sprint(i)
		byID[id] = i
		books[i] = Book{ID: id, Added: 1, LibraryID: lib.primaryID}
	}
	lib.publishBooks(books, byID, false)
	return lib
}

func BenchmarkLibraryStats50k(b *testing.B) {
	lib := libraryWith50kBooks(b)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		stats, err := lib.LibraryStats()
		if err != nil || len(stats) != 1 || stats[0].Books != 50000 {
			b.Fatal(stats, err)
		}
	}
}

func BenchmarkAddLibrary50k(b *testing.B) {
	lib := libraryWith50kBooks(b)
	content, err := os.ReadFile("../archive/testdata/chapters.epub")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		dir := b.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "Chapter.epub"), content, 0600); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if _, err := lib.AddLibrary(fmt.Sprint(i), dir, true); err != nil {
			b.Fatal(err)
		}
	}
}
