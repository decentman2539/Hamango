package reader

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Run with -benchtime=1x in a fresh process for cold-start and peak RSS measurements.
func BenchmarkPreviewBatch(b *testing.B) {
	path := os.Getenv("MG_BENCH_BOOK")
	if path == "" {
		b.Skip("set MG_BENCH_BOOK to an archive with at least 24 pages")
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
	batch := func(round int) time.Duration {
		var wg sync.WaitGroup
		start := time.Now()
		for i := range 24 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				data, err := c.Preview(context.Background(), path, i+1, fmt.Sprintf("%d-%d", round, i))
				if err != nil || len(data) == 0 {
					b.Errorf("page %d: %v", i+1, err)
				}
			}()
		}
		wg.Wait()
		return time.Since(start)
	}
	var cold, hot time.Duration
	b.ResetTimer()
	for i := range b.N {
		cold += batch(i)
		hot += batch(i)
	}
	b.ReportMetric(float64(cold.Microseconds())/1000/float64(b.N), "cold-ms")
	b.ReportMetric(float64(hot.Microseconds())/1000/float64(b.N), "hot-ms")
}
