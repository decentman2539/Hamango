package archive

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestNumericPages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.cbz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, name := range []string{"10.png", "notes.txt", "2.GIF", "1.WeBP"} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, name)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	book, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	if len(book.Pages) != 3 {
		t.Fatal(len(book.Pages))
	}
	for i, want := range []string{"1.WeBP", "2.GIF", "10.png"} {
		if book.Pages[i].Name != want {
			t.Errorf("page %d: %s", i+1, book.Pages[i].Name)
		}
	}
}
