package scan

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestFilesPreserveWalkOrderAndAttributes(t *testing.T) {
	root := t.TempDir()
	var paths []string
	for _, dir := range []string{"A", "A!", "B"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
		for i := range 201 {
			name := fmt.Sprintf("%s/%03d.cbz", dir, i)
			if err := os.WriteFile(filepath.Join(root, name), make([]byte, len(paths)), 0600); err != nil {
				t.Fatal(err)
			}
			paths = append(paths, name)
		}
	}
	files, dirs, err := Files(root, 0)
	if err != nil || dirs != 4 || len(files) != len(paths) {
		t.Fatalf("%d files, %d directories: %v", len(files), dirs, err)
	}
	for i, file := range files {
		if file.Relative != paths[i] || file.Size != int64(i) || file.Modified.IsZero() {
			t.Fatalf("file %d: %+v", i, file)
		}
	}
}

func TestRootMustResolveToDirectory(t *testing.T) {
	dir := t.TempDir()
	book := filepath.Join(dir, "01.cbz")
	if err := os.WriteFile(book, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Files(book, 0); err == nil {
		t.Fatal("regular file accepted as library root")
	}
	link := filepath.Join(t.TempDir(), "books")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	files, directories, err := Files(link, 0)
	if err != nil || directories != 1 || len(files) != 1 || files[0].Relative != "01.cbz" {
		t.Fatal(files, err)
	}
}

func TestFilesSkipFilesystemMetadata(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"Series/01.cbz", "Series/._01.cbz", "Series/@eaDir/03.cbz", "Series/__MACOSX/sub/02.cbz", ".collection/03.pdf"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	files, directories, err := Files(root, 0)
	if err != nil || directories != 3 || len(files) != 2 || files[0].Relative != ".collection/03.pdf" || files[1].Relative != "Series/01.cbz" {
		t.Fatal(files, directories, err)
	}
}

func TestFilesInDirectory(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{"A/inner/1.cbz", "B/2.cbz"} {
		full := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	files, dirs, err := FilesInDirectory(root, "A", 0)
	if err != nil || dirs != 2 || len(files) != 1 || files[0].Relative != "A/inner/1.cbz" {
		t.Fatalf("files=%v dirs=%d err=%v", files, dirs, err)
	}
	if _, _, err := FilesInDirectory(root, "../A", 0); err == nil {
		t.Fatal("accepted a directory outside the library")
	}
}
