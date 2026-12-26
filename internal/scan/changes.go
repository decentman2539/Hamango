package scan

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"hamango/internal/archive"
)

// Changes is a set of library-relative files and whole subtrees. A removed
// path must still match its old books even though it no longer has a type.
type Changes map[string]struct{}

func ChangedPaths(names []string) (Changes, error) {
	if len(names) == 0 {
		return nil, fs.ErrInvalid
	}
	changes := make(Changes, len(names))
	for _, name := range names {
		if !fs.ValidPath(name) || name == "." || !filepath.IsLocal(filepath.FromSlash(name)) || filepath.ToSlash(filepath.FromSlash(name)) != name {
			return nil, fs.ErrInvalid
		}
		for _, part := range strings.Split(name, "/") {
			if archive.FilesystemMetadata(part) {
				return nil, fs.ErrInvalid
			}
		}
		changes[name] = struct{}{}
	}
	for name := range changes {
		if changes.Includes(path.Dir(name)) {
			delete(changes, name)
		}
	}
	return changes, nil
}

func (c Changes) Includes(name string) bool {
	for name != "." && name != "/" {
		if _, ok := c[name]; ok {
			return true
		}
		name = path.Dir(name)
	}
	return false
}

// FilesChanged does not enumerate an archive's neighbours, even for a
// loose book in the root. Only a newly added or moved tree needs a walk.
func (w Walker) FilesChanged(root string, changes Changes) ([]File, int, error) {
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, 0, err
	}
	before, err := os.Stat(base)
	if err != nil {
		return nil, 0, err
	}
	if !before.IsDir() {
		return nil, 0, fs.ErrInvalid
	}
	files := make([]File, 0, len(changes))
	count := 0
next:
	for name := range changes {
		full := base
		var info fs.FileInfo
		for _, part := range strings.Split(name, "/") {
			full = filepath.Join(full, part)
			info, err = os.Lstat(full)
			if errors.Is(err, fs.ErrNotExist) {
				continue next
			}
			if err != nil {
				return nil, count, err
			}
			if info.Mode()&fs.ModeSymlink != 0 {
				return nil, count, fs.ErrInvalid
			}
		}
		if info.IsDir() {
			found, n, err := w.FilesInDirectory(base, name, 0)
			count += n
			if err != nil {
				return nil, count, err
			}
			files = append(files, found...)
		} else if info.Mode().IsRegular() && archive.Supported(name) {
			files = append(files, File{Relative: name, Size: info.Size(), Modified: info.ModTime(), Stamp: archive.FileVersion(info)})
		}
	}
	after, err := os.Stat(root)
	if err != nil {
		return nil, count, err
	}
	if !os.SameFile(before, after) {
		return nil, count, fs.ErrInvalid
	}
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Relative, b.Relative) })
	return files, count, nil
}
