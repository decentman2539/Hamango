package catalog

import (
	"context"
	"database/sql"
	"fmt"
	"hamango/internal/scan"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Point HAMANGO_BENCH_LIBRARY at a read-only directory containing one volume.
// The database lives outside the source and starts empty for every run.
func BenchmarkScanSingleVolume(b *testing.B) {
	root := os.Getenv("HAMANGO_BENCH_LIBRARY")
	if root == "" {
		b.Skip("set HAMANGO_BENCH_LIBRARY to a single-volume directory")
	}
	var first, unchanged, deep time.Duration
	b.ResetTimer()
	for range b.N {
		b.StopTimer()
		db, err := OpenDatabase(filepath.Join(b.TempDir(), "scan.db"))
		if err != nil {
			b.Fatal(err)
		}
		lib, err := Open(root, db)
		if err != nil {
			db.Close()
			b.Fatal(err)
		}
		b.StartTimer()
		for i, elapsed := range []*time.Duration{&first, &unchanged, &deep} {
			start := time.Now()
			var report scan.Report
			if i == 2 {
				report, err = lib.DeepScanLibrary(context.Background(), lib.primaryID)
			} else {
				report, err = lib.ScanLibrary(lib.primaryID, false)
			}
			*elapsed += time.Since(start)
			want := [...]int{1, 0, 1}
			if err != nil || report.Books != 1 || report.Opened != want[i] || len(report.Errors) != 0 {
				db.Close()
				b.Fatalf("phase %d: %+v %v", i, report, err)
			}
		}
		b.StopTimer()
		if err := db.Close(); err != nil {
			b.Fatal(err)
		}
	}
	for key, elapsed := range map[string]time.Duration{"initial": first, "unchanged": unchanged, "deep": deep} {
		b.ReportMetric(float64(elapsed.Microseconds())/float64(b.N), "us/"+key)
	}
}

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
		report, err := lib.ScanLibraryWithProgress(context.Background(), "", false, func(scan.Progress) {})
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
	root, data := benchmarkCBZFiles(b, volumes, nested)
	benchmarkAddOne(b, root, data, volumes, nested, scoped, false)
}

func benchmarkCBZFiles(b *testing.B, volumes int, nested bool) (string, []byte) {
	b.Helper()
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
	return root, data
}

// BenchmarkLibraryScan5000CBZ covers startup checkpoints and the same per-library
// refresh entry point used by manual and scheduled jobs.
func BenchmarkLibraryScan5000CBZ(b *testing.B) {
	const volumes = 5000
	root, data := benchmarkCBZFiles(b, volumes, true)
	b.Run("Initial", func(b *testing.B) {
		dir := b.TempDir()
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			b.StopTimer()
			db, err := OpenDatabase(filepath.Join(dir, fmt.Sprintf("%d.db", i)))
			if err != nil {
				b.Fatal(err)
			}
			db.SetMaxOpenConns(1)
			lib, err := Open(root, db)
			if err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
			report, err := lib.ScanLibraryWithProgress(context.Background(), "", false, func(scan.Progress) {})
			b.StopTimer()
			if err != nil || report.Books != volumes || report.Opened != volumes || len(report.Errors) != 0 {
				b.Fatalf("%+v %v", report, err)
			}
			var count int
			if err := db.QueryRow("SELECT COUNT(DISTINCT digest) FROM volume_identity").Scan(&count); err != nil || count != volumes {
				b.Fatalf("distinct identities: %d, %v", count, err)
			}
			if err := db.Close(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Unchanged", func(b *testing.B) {
		db, err := OpenDatabase(filepath.Join(b.TempDir(), "catalog.sqlite"))
		if err != nil {
			b.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		lib, err := Load(root, db)
		if err != nil {
			b.Fatal(err)
		}
		version := lib.Version()
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			report, err := lib.ScanLibraryWithProgress(context.Background(), lib.primaryID, false, func(scan.Progress) {})
			if err != nil || report.Books != volumes || report.Opened != 0 || len(report.Errors) != 0 || lib.Version() != version {
				b.Fatalf("%+v %v", report, err)
			}
		}
		b.StopTimer()
	})
	b.Run("AddOne", func(b *testing.B) {
		benchmarkAddOne(b, root, data, volumes, true, false, true)
	})
}

func benchmarkAddOne(b *testing.B, root string, data []byte, volumes int, nested, scoped, single bool) {
	b.Helper()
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
	if single {
		refresh = func() (scan.Report, error) {
			return lib.ScanLibraryWithProgress(context.Background(), lib.primaryID, false, func(scan.Progress) {})
		}
	}
	expectedBooks := volumes + 1
	expectedDirectories := 1
	if nested {
		expectedDirectories += (volumes + 99) / 100
	}
	if scoped {
		refresh = func() (scan.Report, error) {
			return lib.ScanLibraryWithProgress(context.Background(), lib.primaryID, false, nil, directory)
		}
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

// BenchmarkScanChanges measures one live event in an already published
// library. The other library must remain untouched by a scoped refresh.
func BenchmarkScanChanges(b *testing.B) {
	for _, n := range []int{5000, 50000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			root, data := benchmarkCBZFiles(b, n, true)
			db, err := OpenDatabase(filepath.Join(b.TempDir(), "db"))
			if err != nil {
				b.Fatal(err)
			}
			defer db.Close()
			lib, err := Load(root, db)
			if err != nil {
				b.Fatal(err)
			}
			other := b.TempDir()
			fixture(b, other, "other.cbz")
			if _, err = lib.AddLibrary("other", other, false); err != nil {
				b.Fatal(err)
			}
			for _, action := range []string{"Full", "Event", "Replace", "Add"} {
				b.Run(action, func(b *testing.B) {
					var r scan.Report
					var err error
					const existing = "series-001/00123.cbz"
					const added = "series-001/new.cbz"
					update := func(scan.Progress) {}
					b.ReportAllocs()
					b.ResetTimer()
					for i := range b.N {
						name := existing
						if action == "Add" {
							name = added
						}
						change := action == "Replace" || action == "Add"
						if change {
							b.StopTimer()
							if err = os.WriteFile(filepath.Join(root, name), fmt.Appendf(append([]byte(nil), data...), "%s-%08d", action, i), 0600); err != nil {
								b.Fatal(err)
							}
							b.StartTimer()
						}
						if action == "Full" {
							r, err = lib.ScanLibraryWithProgress(context.Background(), "", false, update)
						} else {
							r, err = lib.ScanChanges(context.Background(), lib.primaryID, update, []string{name})
						}
						if err != nil || len(r.Errors) != 0 || (r.Opened == 1) != change || action == "Full" && r.Books != n+1 || action != "Full" && r.Books != 1 {
							b.Fatal(r, err)
						}
						if action == "Add" {
							b.StopTimer()
							if err = os.Remove(filepath.Join(root, name)); err != nil {
								b.Fatal(err)
							}
							if r, err = lib.ScanChanges(context.Background(), lib.primaryID, update, []string{name}); err != nil || r.Books != 0 {
								b.Fatal(r, err)
							}
							b.StartTimer()
						}
					}
				})
			}
		})
	}
}
