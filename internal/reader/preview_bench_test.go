package reader

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// Run with -benchtime=1x in a fresh process for cold-start and peak RSS measurements.
func BenchmarkPreviewBatch(b *testing.B) {
	benchmarkPageBatch(b, 24, func(c *Covers, ctx context.Context, path string, page int, version string) ([]byte, error) {
		data, _, err := c.Preview(ctx, path, page, version)
		return data, err
	})
}

func BenchmarkStripPreviewBatch(b *testing.B) {
	benchmarkPageBatch(b, 24, func(c *Covers, ctx context.Context, path string, page int, version string) ([]byte, error) {
		data, _, err := c.StripPreview(ctx, path, page, version, false)
		return data, err
	})
}

// Use an archive whose first 48 pages qualify for the saving mode.
// An original-image fallback would otherwise make a regression look faster.
func BenchmarkReadingBatch(b *testing.B) {
	benchmarkPageBatch(b, 48, readTestImage)
}

func benchmarkPageBatch(b *testing.B, pages int, render func(*Covers, context.Context, string, int, string) ([]byte, error)) {
	path := os.Getenv("HAMANGO_BENCH_BOOK")
	if path == "" {
		b.Skipf("set HAMANGO_BENCH_BOOK to an archive with at least %d pages", pages)
	}
	db, err := sql.Open("sqlite3", filepath.Join(b.TempDir(), "preview.sqlite"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	c, err := NewCovers(db)
	if err != nil {
		b.Fatal(err)
	}
	defer c.Close()
	batch := func(round int, latencies []time.Duration) time.Duration {
		var wg sync.WaitGroup
		start := time.Now()
		for i := range pages {
			wg.Add(1)
			go func() {
				defer wg.Done()
				data, err := render(c, context.Background(), path, i+1, fmt.Sprintf("%d-%d", round, i))
				if latencies != nil {
					latencies[i] = time.Since(start)
				}
				if err != nil || len(data) == 0 {
					b.Errorf("page %d: %v", i+1, err)
				}
			}()
		}
		wg.Wait()
		return time.Since(start)
	}
	var cold, verified, hot time.Duration
	latencies := make([]time.Duration, pages*b.N)
	b.ResetTimer()
	for i := range b.N {
		start := time.Now()
		cold += batch(i, latencies[i*pages:(i+1)*pages])
		c.checks.wg.Wait()
		verified += time.Since(start)
		hot += batch(i, nil)
	}
	b.StopTimer()
	slices.Sort(latencies)
	b.ReportMetric(float64(latencies[(len(latencies)*95-1)/100].Microseconds())/1000, "cold-p95-ms")
	b.ReportMetric(float64(cold.Microseconds())/1000/float64(b.N), "cold-ms")
	b.ReportMetric(float64(verified.Microseconds())/1000/float64(b.N), "verified-ms")
	b.ReportMetric(float64(hot.Microseconds())/1000/float64(b.N), "hot-ms")
}
