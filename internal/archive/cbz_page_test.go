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
	const pages = 1000
	filename := filepath.Join(b.TempDir(), "large.cbz")
	f, err := os.Create(filename)
	if err != nil {
		b.Fatal(err)
	}
	z := zip.NewWriter(f)
	for i := range pages {
		n := i*37%pages + 1
		w, err := z.Create(fmt.Sprintf("chapter/%d.jpg", n))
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
