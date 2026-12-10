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
	benchmarkInitialScan(b, "../archive/testdata/panels.epub", ".epub")
}

func BenchmarkInitialScan50000CBZ(b *testing.B) {
	fixtureDir := b.TempDir()
	fixture(b, fixtureDir, "sample.cbz")
	benchmarkInitialScan(b, filepath.Join(fixtureDir, "sample.cbz"), ".cbz")
}

func benchmarkInitialScan(b *testing.B, sample, extension string) {
	b.Helper()
	const volumes = 50000
	root := b.TempDir()
	data, err := os.ReadFile(sample)
	if err != nil {
		b.Fatal(err)
	}
	for i := range volumes {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("%05d%s", i, extension)), data, 0600); err != nil {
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
		if err != nil || report.Books != volumes {
			b.Fatalf("%+v %v", report, err)
		}
		if err := db.Close(); err != nil {
			b.Fatal(err)
		}
	}
}
