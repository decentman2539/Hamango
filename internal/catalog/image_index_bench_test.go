package catalog

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"hamango/internal/reader"
)

// Run with -benchtime=1x in a fresh process for peak RSS measurements.
// The source is read-only. Only index construction, not the scan, is timed.
func BenchmarkBuildImageIndex(b *testing.B) {
	root := os.Getenv("HAMANGO_BENCH_LIBRARY")
	if root == "" {
		b.Skip("set HAMANGO_BENCH_LIBRARY to a directory of readable comics")
	}
	db, err := OpenDatabase(filepath.Join(b.TempDir(), "catalog.sqlite"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	lib, report, err := LoadWithReport(root, db)
	if err != nil || len(report.Errors) != 0 {
		b.Fatalf("library scan: %d errors, %v", len(report.Errors), err)
	}
	covers, err := reader.NewCovers(db)
	if err != nil {
		b.Fatal(err)
	}
	defer covers.Close()
	covers.BindCoverSource(lib.CoverSource)
	preview := func(book Book, stamp string) WorkPreviews {
		return covers.IndexPreviews(book.ID, book.Path, book.CoverVersion(book.FileVersion()), stamp)
	}
	var volumes, pages int
	for _, book := range lib.List() {
		if searchableImageBook(&book) {
			volumes++
			pages += book.bodyCount()
		}
	}
	if pages == 0 {
		b.Fatal("no searchable comic pages")
	}

	ctx := context.Background()
	b.StopTimer()
	b.ResetTimer()
	for range b.N {
		if err := covers.ClearCache(ctx, "previews", ""); err != nil {
			b.Fatal(err)
		}
		lib.ConfigureImageSearch(b.TempDir())
		if err := lib.EnableImageSearch(ctx); err != nil {
			b.Fatal(err)
		}
		<-lib.imageSearch.wake
		b.StartTimer()
		lib.buildImageIndex(ctx, preview)
		b.StopTimer()
		status := lib.ImageSearchStatus(func(string) bool { return true })
		if status.Indexed != volumes || status.Failed != 0 || status.Building {
			b.Fatalf("incomplete image index: %+v, want %d volumes", status, volumes)
		}
	}
	b.ReportMetric(float64(pages)*float64(b.N)/b.Elapsed().Seconds(), "pages/s")
	b.ReportMetric(float64(volumes), "volumes/op")
	stats, err := covers.CacheStats(ctx)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(stats.Previews.Count), "previews")
	b.ReportMetric(float64(stats.Previews.Bytes), "preview-bytes")
}
