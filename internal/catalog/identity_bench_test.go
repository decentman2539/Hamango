package catalog

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

func BenchmarkRestoredVolumeIdentities(b *testing.B) {
	benchmarkVolumeIdentities(b, false)
}

func BenchmarkAddVolumeIdentity(b *testing.B) {
	benchmarkVolumeIdentities(b, true)
}

func benchmarkVolumeIdentities(b *testing.B, add bool) {
	b.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(b.TempDir(), "catalog.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })
	_, err = db.Exec(identitySchema + `WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<50000)
 INSERT INTO volume_identity(id,library_id,source,digest) SELECT printf('%064x',i),'A0000001',printf('%d.cbz',i),printf('%064x',i) FROM seq`)
	if err != nil {
		b.Fatal(err)
	}
	lib := Library{byID: make(map[string]int), db: db}
	for i := 1; i <= 50000; i++ {
		id := fmt.Sprintf("%064x", i)
		lib.byID[id] = len(lib.books)
		lib.books = append(lib.books, Book{ID: id, LibraryID: testLibrary, Source: fmt.Sprintf("%d.cbz", i), digest: id, Added: 1})
	}
	staged := append([]Book(nil), lib.books...)
	if add {
		staged = append(staged, Book{Source: "new.cbz", LibraryID: testLibrary, digest: "new"})
	}
	title := "修订标题"
	first := staged[0].ID
	edits := map[string]MetadataEdit{first: {Title: &title}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if add {
			staged[len(staged)-1].ID = ""
		}
		if err := lib.assignIdentities(staged, edits, scanCommit{previous: lib.byID}); err != nil {
			b.Fatal(err)
		}
		if add && staged[len(staged)-1].ID == "" {
			b.Fatal("missing new identity")
		}
		if staged[0].ID != first || staged[0].Title != title {
			b.Fatal("lost restored identity or metadata")
		}
	}
}
