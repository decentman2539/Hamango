package archive

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Use a fresh test process and -benchtime=1x to include the first directory read.
func BenchmarkReadingSession(b *testing.B) {
	path := os.Getenv("HAMANGO_BENCH_BOOK")
	if path == "" {
		b.Skip("set HAMANGO_BENCH_BOOK to a readable ZIP or CBZ")
	}
	book, err := Open(path)
	if err != nil {
		b.Fatal(err)
	}
	count := len(book.Pages)
	book.Close()
	ctx := context.Background()
	for _, stride := range []int{1, 733} {
		b.Run(fmt.Sprintf("stride%d", stride), func(b *testing.B) {
			b.ReportAllocs()
			var open, total time.Duration
			b.ResetTimer()
			for i := range b.N * 100 {
				start := time.Now()
				r, _, err := OpenPage(ctx, path, i*stride%count+1)
				if err != nil {
					b.Fatal(err)
				}
				open += time.Since(start)
				_, err = io.Copy(io.Discard, r)
				if closeErr := r.Close(); err != nil || closeErr != nil {
					b.Fatalf("read %v, close %v", err, closeErr)
				}
				total += time.Since(start)
			}
			b.ReportMetric(float64(open.Microseconds())/float64(100*b.N), "open-us/page")
			b.ReportMetric(float64(total.Microseconds())/float64(100*b.N), "total-us/page")
		})
	}
	b.Run("sizes", func(b *testing.B) {
		b.ReportAllocs()
		var first, repeat time.Duration
		for range b.N {
			for _, elapsed := range []*time.Duration{&first, &repeat} {
				start := time.Now()
				sizes, err := PageSizes(ctx, path, count)
				*elapsed += time.Since(start)
				if err != nil || len(sizes) != count {
					b.Fatal(err)
				}
				var unknown int
				for _, s := range sizes {
					if s.Width == 0 || s.Height == 0 {
						unknown++
					}
				}
				b.ReportMetric(float64(unknown), "unknown")
			}
		}
		b.ReportMetric(float64(first.Microseconds())/float64(b.N), "first-us")
		b.ReportMetric(float64(repeat.Microseconds())/float64(b.N), "repeat-us")
	})
}

func BenchmarkOpenCBZPage(b *testing.B) {
	benchmarkOpenCBZPage(b, 37)
}

func BenchmarkOpenOrderedCBZPage(b *testing.B) {
	benchmarkOpenCBZPage(b, 1)
}

func benchmarkOpenCBZPage(b *testing.B, stride int) {
	const pages = 1000
	filename := filepath.Join(b.TempDir(), "large.cbz")
	f, err := os.Create(filename)
	if err != nil {
		b.Fatal(err)
	}
	z := zip.NewWriter(f)
	for i := range pages {
		n := i*stride%pages + 1
		w, err := z.Create(fmt.Sprintf("Chapter/Page%d.jpg", n))
		if err != nil {
			b.Fatal(err)
		}
		if _, err := fmt.Fprint(w, n); err != nil {
			b.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		b.Fatal(err)
	}
	if err := f.Close(); err != nil {
		b.Fatal(err)
	}
	page := 1
	b.ResetTimer()
	for range b.N {
		r, _, err := OpenPage(context.Background(), filename, page)
		if err != nil {
			b.Fatal(err)
		}
		_, err = io.Copy(io.Discard, r)
		closeErr := r.Close()
		if err != nil || closeErr != nil {
			b.Fatalf("read %v, close %v", err, closeErr)
		}
		page = page%pages + 1
	}
}

// Compare heap allocations while streaming small and large stored image entries.
func BenchmarkCBZStreamSize(b *testing.B) {
	for _, size := range []int{64 << 10, 4754865} {
		b.Run(fmt.Sprintf("%d_bytes", size), func(b *testing.B) {
			filename := filepath.Join(b.TempDir(), "pages.cbz")
			file, err := os.Create(filename)
			if err != nil {
				b.Fatal(err)
			}
			z := zip.NewWriter(file)
			entry, err := z.CreateHeader(&zip.FileHeader{Name: "01.jpg", Method: zip.Store})
			if err != nil {
				b.Fatal(err)
			}
			if _, err := entry.Write(make([]byte, size)); err != nil {
				b.Fatal(err)
			}
			if err := z.Close(); err != nil {
				b.Fatal(err)
			}
			if err := file.Close(); err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(size))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				stream, _, err := OpenPage(context.Background(), filename, 1)
				if err != nil {
					b.Fatal(err)
				}
				n, err := io.Copy(io.Discard, stream)
				closeErr := stream.Close()
				if err != nil || closeErr != nil || n != int64(size) {
					b.Fatalf("streamed %d bytes: read %v, close %v", n, err, closeErr)
				}
			}
		})
	}
}
