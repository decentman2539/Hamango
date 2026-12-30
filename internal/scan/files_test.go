package scan

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"hamango/internal/archive"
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

func TestDiscoveryScopes(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(t.TempDir(), "library")
	if err := os.Symlink(dir, root); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"0.zip", "A/书/1.CBZ", "A/书/2.cbr", "A/B/3.pdf", "A!/4.epub", "A/._5.cbz", "A/@eaDir/6.cbz", "A/书/note.txt"} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, pair := range [][2]string{{"A/B", "A/link"}, {"0.zip", "A/linked.zip"}} {
		if err := os.Symlink(filepath.Join(dir, pair[0]), filepath.Join(dir, pair[1])); err != nil {
			t.Fatal(err)
		}
	}
	w := Walker{Limit: func() int { return 1 }}
	all, dirs, err := w.FilesInDirectory(root, ".", 5)
	if err != nil || dirs != 5 || len(all) != 5 || all[1].Relative != "A/B/3.pdf" || all[4].Relative != "A!/4.epub" {
		t.Fatal(all, dirs, err)
	}
	found, dirs, err := w.FilesInDirectory(root, "A", 0)
	if err != nil || dirs != 3 || !slices.Equal(found, all[1:4]) {
		t.Fatal(found, dirs, err)
	}
	changes, err := ChangedPaths([]string{"A/书/1.CBZ", "A", "0.zip", "gone/sub", "A/书", "A/B"})
	if err != nil || len(changes) != 3 || !changes.Includes("A/书/2.cbr") || !changes.Includes("gone/sub/old.cbz") || changes.Includes("A!/4.epub") {
		t.Fatal(changes, err)
	}
	found, dirs, err = w.FilesChanged(root, changes)
	if err != nil || dirs != 3 || !slices.Equal(found, all[:4]) {
		t.Fatal(found, dirs, err)
	}
	for _, name := range []string{"A/link", "A/link/3.pdf", "A/linked.zip"} {
		if _, _, err := w.FilesInDirectory(root, name, 0); err == nil {
			t.Fatal("accepted linked directory", name)
		}
		if _, _, err := w.FilesChanged(root, Changes{name: {}}); err == nil {
			t.Fatal("accepted linked change", name)
		}
	}
}

func TestDiscoverySeesSameSizeReplacement(t *testing.T) {
	root := t.TempDir()
	name := "one/two/03.cbz"
	filename := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	old, _, err := Files(root, 0)
	if err != nil || len(old) != 1 {
		t.Fatal(old, err)
	}
	if err := os.WriteFile(filename+".new", []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filename+".new", old[0].Modified, old[0].Modified); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filename+".new", filename); err != nil {
		t.Fatal(err)
	}
	full, _, err := Files(root, 1)
	if err != nil || len(full) != 1 {
		t.Fatal(full, err)
	}
	info, err := os.Stat(filename)
	if err != nil {
		t.Fatal(err)
	}
	if full[0].Stamp != archive.FileVersion(info) || full[0].Stamp != "" && full[0].Stamp == old[0].Stamp {
		t.Fatal(old, full)
	}
	delta, dirs, err := (Walker{}).FilesChanged(root, Changes{name: {}})
	if err != nil || dirs != 0 || !slices.Equal(delta, full) {
		t.Fatal(delta, dirs, err)
	}
}

func TestDiscoveryAppliesCurrentLimitToChangedFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "series"), 0700); err != nil {
		t.Fatal(err)
	}
	changes := make(Changes)
	for i := range 650 {
		name := fmt.Sprintf("series/%04d.cbz", i)
		changes[name] = struct{}{}
		if i%7 != 0 {
			if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	all, _, err := Files(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	// An administrator can lower the scan limit while a download is ongoing.
	calls := 0
	w := Walker{Limit: func() int {
		calls++
		if calls == 1 {
			return 4
		}
		return 1
	}}
	delta, dirs, err := w.FilesChanged(root, changes)
	if err != nil || dirs != 0 || calls < 2 || !slices.Equal(delta, all) {
		t.Fatalf("limit reads %d, files %d/%d, directories %d: %v", calls, len(delta), len(all), dirs, err)
	}
}

func TestChangedTreeRejectsRedirectedParent(t *testing.T) {
	t.Run("subtree", func(t *testing.T) {
		checkRedirectedParent(t, Changes{"series/incoming": {}})
	})
	t.Run("siblings", func(t *testing.T) {
		checkRedirectedParent(t, Changes{"series/incoming/old.cbz": {}, "series/incoming/new.cbz": {}})
	})
}

func checkRedirectedParent(t *testing.T, changes Changes) {
	t.Helper()
	root := t.TempDir()
	parent := filepath.Join(root, "series")
	if err := os.MkdirAll(filepath.Join(parent, "incoming"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "incoming", "new.cbz"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	// The same leaves remain readable through the redirected path. Do not
	// commit this stale change list; the scheduler will reconcile the tree.
	moved := false
	w := Walker{Limit: func() int {
		if !moved {
			if err := os.Rename(parent, parent+".moved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(parent+".moved", parent); err != nil {
				t.Fatal(err)
			}
			moved = true
		}
		return 1
	}}
	files, _, err := w.FilesChanged(root, changes)
	if !moved || err == nil || len(files) > 0 {
		t.Fatal(moved, files, err)
	}
}

func TestChangedTreeRequiresLocalNames(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"", ".", "A/../B", "A//B", "A/__MACOSX/incoming", "A/._partial/new.zip"} {
		if _, err := ChangedPaths([]string{name}); err == nil {
			t.Errorf("accepted change %q", name)
		}
		// The catalog can also supply changed names directly when following
		// hard-link identity, bypassing ChangedPaths.
		if _, _, err := (Walker{}).FilesChanged(root, Changes{name: {}}); err == nil {
			t.Errorf("accepted direct change %q", name)
		}
	}
}

func TestWalkerObservesReadDir(t *testing.T) {
	root := t.TempDir()
	for _, sub := range []string{"a", "b", "c"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	w := Walker{ObserveIO: func(time.Duration, int) { calls++ }}
	files, dirs, err := w.FilesInDirectory(root, ".", 0)
	if err != nil || len(files) != 0 || dirs != 4 {
		t.Fatalf("got files=%d dirs=%d err=%v", len(files), dirs, err)
	}
	if calls < 4 {
		t.Fatalf("expected ReadDir observations for all 4 dirs, got %d", calls)
	}
}
