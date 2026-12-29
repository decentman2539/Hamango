package catalog

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"hamango/internal/reader"
	"hamango/internal/scan"
)

// Only file names and types participate in reconciliation. Keep the catalog
// synthetic and the actual cache directory local to the benchmark.
func imageCacheFixture(tb testing.TB, n, small int) *Library {
	tb.Helper()
	lib := &Library{
		books: make([]Book, n), byID: make(map[string]int, n),
		libraryStats: map[string]LibraryStats{"main": {Books: n - small}, "extra": {Books: small}},
		version:      "one",
		order:        make(map[string][]int),
	}
	idx := &lib.imageSearch
	idx.setLibrary(Source{ID: "main", Name: "Main", ImageSearch: true})
	idx.setLibrary(Source{ID: "extra", Name: "Extra", ImageSearch: true})
	idx.dir = tb.TempDir()
	idx.entries = make(map[string]imageEntry, n)
	idx.wake = make(chan struct{}, 1)
	for i := range lib.books {
		library := "main"
		if i >= n-small {
			library = "extra"
		}
		id := fmt.Sprintf("%016x", i)
		b := Book{ID: id, LibraryID: library, Source: "series/" + strconv.Itoa(i) + ".cbz", Pages: 200 + i%10, analysisVersion: 4}
		b.version.Stamp = "fd03-" + id + "-68b9bfbe-01df7140-17c0af5219196910-1cbf801"
		lib.books[i] = b
		lib.byID[id] = i
		lib.order[library] = append(lib.order[library], i)
		e := newImageEntry(&b)
		idx.entries[id] = e
		for _, name := range []string{e.name, e.name + ".prints"} {
			if err := os.WriteFile(filepath.Join(idx.dir, name), nil, 0600); err != nil {
				tb.Fatal(err)
			}
		}
	}
	return lib
}

func BenchmarkImageReconcile(b *testing.B) {
	const n, small = 50000, 100
	lib := imageCacheFixture(b, n, small)
	ctx := context.Background()
	full := scan.PageTask{Scope: scan.Scope{Kind: scan.Full}}
	bulk := make([]string, n)
	for i := range bulk {
		bulk[i] = lib.books[i].ID
	}
	for _, tc := range []struct {
		name string
		task scan.PageTask
		hits int
	}{
		{"startup", full, n},
		{"all", full, n},
		{"large", scan.PageTask{Scope: scan.Scope{Kind: scan.Full, LibraryID: "main"}}, n - small},
		{"small", scan.PageTask{Scope: scan.Scope{Kind: scan.Full, LibraryID: "extra"}}, small},
		{"delta", scan.PageTask{Report: scan.Report{ImageIDs: []string{lib.books[0].ID, lib.books[n-1].ID}}}, 2},
		{"bulk", scan.PageTask{Report: scan.Report{ImageIDs: bulk}}, n},
	} {
		b.Run(tc.name, func(b *testing.B) {
			idx := &lib.imageSearch
			b.ReportAllocs()
			for range b.N {
				if tc.name == "startup" {
					idx.entries = nil
					for _, l := range idx.libraries {
						l.planned = make(map[string]chan struct{})
					}
				}
				if !lib.queueImagePages(tc.task) {
					b.Fatal("not scheduled")
				}
				<-idx.wake
				task := idx.pending[0]
				idx.pending = idx.pending[:0]
				q, cached, err := lib.imageQueue(ctx, task)
				if err != nil || len(q) != 0 || cached != tc.hits {
					b.Fatal(len(q), cached, err)
				}
			}
		})
	}
	b.Run("status", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if status := lib.ImageSearchStatus(func(string) bool { return true }); status.Indexed != n {
				b.Fatal(status)
			}
		}
	})
	b.Run("small-scope", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			status, candidates, _ := lib.imageScope(func(id string) bool { return id == "extra" }, true)
			if status.Indexed != small || len(candidates) != small {
				b.Fatal(status, len(candidates))
			}
		}
	})
}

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
		lib.ConfigureImageSearch(b.TempDir(), nil)
		setImageLibrary(b, lib, lib.primaryID, true)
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
