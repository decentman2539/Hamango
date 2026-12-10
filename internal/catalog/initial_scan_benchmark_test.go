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

func BenchmarkAddOneTo50000CBZ(b *testing.B) {
	benchmarkAddOneTo50000CBZ(b, false, false)
}

func BenchmarkAddOneTo50000CBZNested(b *testing.B) {
	benchmarkAddOneTo50000CBZ(b, true, false)
}

func BenchmarkAddOneTo50000CBZNestedScoped(b *testing.B) {
	benchmarkAddOneTo50000CBZ(b, true, true)
}

func benchmarkAddOneTo50000CBZ(b *testing.B, nested, scoped bool) {
	const volumes = 50000
	root := b.TempDir()
	fixture(b, root, "00000.cbz")
	data, err := os.ReadFile(filepath.Join(root, "00000.cbz"))
	if err != nil {
		b.Fatal(err)
	}
	folder := root
	for i := 1; i < volumes; i++ {
		if nested && (i == 1 || i%100 == 0) {
			folder = filepath.Join(root, fmt.Sprintf("series-%03d", i/100))
			if err := os.Mkdir(folder, 0700); err != nil {
				b.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(folder, fmt.Sprintf("%05d.cbz", i)), fmt.Appendf(append([]byte(nil), data...), "%08d", i), 0600); err != nil {
			b.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite3", filepath.Join(b.TempDir(), "catalog.sqlite"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		b.Fatal(err)
	}
	directory := "."
	if nested {
		directory = "series-001"
	}
	refresh := lib.Refresh
	expectedBooks := volumes + 1
	expectedDirectories := 1
	if nested {
		expectedDirectories = 501
	}
	if scoped {
		refresh = func() (scan.Report, error) { return lib.ScanDirectories(1, []string{directory}) }
		expectedBooks = 101
		expectedDirectories = 1
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.StopTimer()
	for i := range b.N {
		added := filepath.Join(root, directory, fmt.Sprintf("added-%d.cbz", i))
		if err := os.WriteFile(added, fmt.Appendf(append([]byte(nil), data...), "added-%08d", i), 0600); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		report, err := refresh()
		b.StopTimer()
		if err != nil || report.Books != expectedBooks || report.Directories != expectedDirectories || report.Opened != 1 || len(report.Errors) != 0 {
			b.Fatalf("%+v %v", report, err)
		}
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM shelf").Scan(&count); err != nil || count != volumes+1 {
			b.Fatalf("shelf contains %d volumes: %v", count, err)
		}
		if err := os.Remove(added); err != nil {
			b.Fatal(err)
		}
		if report, err := lib.Refresh(); err != nil || report.Books != volumes || report.Opened != 0 || len(report.Errors) != 0 {
			b.Fatalf("reset: %+v %v", report, err)
		}
	}
}
