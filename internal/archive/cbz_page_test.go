package archive

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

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
