package scan

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRootMustResolveToDirectory(t *testing.T) {
	dir := t.TempDir()
	book := filepath.Join(dir, "01.cbz")
	if err := os.WriteFile(book, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Files(book); err == nil {
		t.Fatal("regular file accepted as library root")
	}
	link := filepath.Join(t.TempDir(), "books")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	files, directories, err := Files(link)
	if err != nil || directories != 1 || len(files) != 1 || files[0].Relative != "01.cbz" {
		t.Fatal(files, err)
	}
}
