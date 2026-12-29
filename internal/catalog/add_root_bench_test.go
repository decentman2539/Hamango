package catalog

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Measure the database commit for an added empty library with an existing shelf.
func BenchmarkCommitAddedLibrary50k(b *testing.B) {
	lib := libraryWith50kBooks(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		name := fmt.Sprint(i)
		source := Source{ID: fmt.Sprintf("A%07d", i+2), Name: name, Path: "/benchmark/" + name}
		if err := lib.recordDiscoveries(nil, lib.byID, scanCommit{newSource: &source, runID: "test"}); err != nil {
			b.Fatal(err)
		}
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
	for i := range books {
		id := fmt.Sprint(i)
		lib.byID[id] = i
		books[i] = Book{ID: id, Added: 1, LibraryID: lib.primaryID}
	}
	lib.publishBooks(books, lib.byID, false)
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
