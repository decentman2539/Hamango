package catalog

import (
	"database/sql"
	"fmt"
	"mangagopher/internal/scan"
	"os"
	"path/filepath"
	"testing"
)

func BenchmarkInitialScan50000EPUB(b *testing.B) {
	root := b.TempDir()
	data, err := os.ReadFile("../archive/testdata/panels.epub")
	if err != nil {
		b.Fatal(err)
	}
	for i := range 50000 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("%05d.epub", i)), data, 0600); err != nil {
			b.Fatal(err)
		}
	}
	dir := b.TempDir()
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		db, err := sql.Open("sqlite3", filepath.Join(dir, fmt.Sprintf("%d.db", i)))
		if err != nil {
			b.Fatal(err)
		}
		lib, err := Open(root, db)
		if err != nil {
			b.Fatal(err)
		}
		report, err := lib.ScanLibraryWithProgress(0, false, func(scan.Progress) {})
		if err != nil || report.Books != 50000 {
			b.Fatalf("%+v %v", report, err)
		}
		if err := db.Close(); err != nil {
			b.Fatal(err)
		}
	}
}
