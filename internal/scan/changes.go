package scan

import (
	"errors"
	"io/fs"
	"os"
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
		if name == "." || validateScanPath(name) != nil {
			return nil, fs.ErrInvalid
		}
		changes[name] = struct{}{}
	}
	changes.compact()
	return changes, nil
}

// A directory notification covers all descendants, even missing ones.
func (c Changes) compact() {
	for name := range c {
		if i := strings.LastIndexByte(name, '/'); i >= 0 && c.Includes(name[:i]) {
			delete(c, name)
		}
	}
}

// The watcher and catalog pass clean, slash-separated relative paths.
// Truncate at component boundaries instead of re-cleaning every ancestor.
func (c Changes) Includes(name string) bool {
	for name != "." && name != "" && name != "/" {
		if _, ok := c[name]; ok {
			return true
		}
		i := strings.LastIndexByte(name, '/')
		if i < 0 {
			return false
		}
		name = name[:i]
	}
	return false
}

// FilesChanged does not enumerate an archive's neighbours, even for a
// loose book in the root. Only a newly added or moved tree needs a walk.
func (w Walker) FilesChanged(root string, changes Changes) ([]File, int, error) {
	base, before, err := resolveRoot(root)
	if err != nil {
		return nil, 0, err
	}
	files := make([]File, 0, len(changes))
	count := 0
	// Events for a downloaded series often share all their ancestors.
	// Check each parent once, and revalidate its identity before returning.
	dirs := make(map[string]checkedDir)
	collect := func(name, full string, info fs.FileInfo) error {
		if info.IsDir() {
			dirs[full] = checkedDir{info: info}
			var n int
			files, n, err = w.walk(full, name, files, nil)
			count += n
			return err
		}
		if info.Mode().IsRegular() && archive.Supported(name) {
			files = append(files, fileFromInfo(name, info))
		}
		return nil
	}
	err = w.visitChanges(base, changes, dirs, collect)
	if err != nil {
		return nil, count, err
	}
	for path, initial := range dirs {
		if !initial.reused && count == 0 {
			continue
		}
		now, err := os.Lstat(path)
		if initial.info == nil && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, count, err
		}
		if initial.info == nil || !now.IsDir() || !os.SameFile(initial.info, now) {
			return nil, count, fs.ErrInvalid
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

// Batch sibling lookups, then visit serially: a changed directory may itself
// need every available worker. Missing entries are removals, not walk errors.
func (w Walker) visitChanges(base string, changes Changes, dirs map[string]checkedDir, visit func(string, string, fs.FileInfo) error) error {
	type change struct {
		name, full string
		info       fs.FileInfo
	}
	var pending []change
	flush := func() error {
		err := w.statBatch(len(pending), func(i int) error {
			info, err := statNoLink(pending[i].full)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			pending[i].info = info
			return err
		})
		if err != nil {
			return err
		}
		for _, p := range pending {
			if p.info != nil {
				if err := visit(p.name, p.full, p.info); err != nil {
					return err
				}
			}
		}
		pending = pending[:0]
		return nil
	}
	for name := range changes {
		if err := w.err(); err != nil {
			return err
		}
		if name == "." || validateScanPath(name) != nil {
			return fs.ErrInvalid
		}
		full, info, err := statChild(base, name, dirs)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info != nil {
			if err := visit(name, full, info); err != nil {
				return err
			}
			continue
		}
		if pending == nil {
			pending = make([]change, 0, min(len(changes), statBatchSize))
		}
		pending = append(pending, change{name: name, full: full})
		if len(pending) == statBatchSize {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if len(pending) > 0 {
		return flush()
	}
	return nil
}
