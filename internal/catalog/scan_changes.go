package catalog

import (
	"hamango/internal/archive"
	"hamango/internal/scan"
)

// Under scanMu, recheck only the additional names sharing a changed inode.
func (lib *Library) filesChanged(source Source, changes scan.Changes) ([]scan.File, int, error) {
	files, count, err := lib.Scanner.FilesChanged(source.Path, changes)
	if err != nil {
		return nil, count, err
	}
	linked, keys := lib.linkedChanges(source.ID, changes, files)
	if len(linked) == 0 {
		return files, count, nil
	}
	extra, n, err := lib.Scanner.FilesChanged(source.Path, linked)
	// A deleted inode may already have been recycled for an unrelated
	// volume. Expand only if the old name still points to a changed inode.
	for _, f := range extra {
		_, candidate := linked[f.Relative]
		if _, ok := keys[archive.LinkKey(f.Stamp)]; candidate && ok {
			changes[f.Relative] = struct{}{}
			files = append(files, f)
		}
	}
	return files, count + n, err
}

// A directory watch reports only the path used to add, remove or rewrite a
// link. The new file supplies the inode for additions, the old snapshot for
// deletions, and a replacement can affect both sets of links.
func (lib *Library) linkedChanges(libraryID string, changes scan.Changes, files []scan.File) (scan.Changes, map[string]struct{}) {
	keys := make(map[string]struct{})
	for _, f := range files {
		if f.Stamp != "" {
			keys[archive.LinkKey(f.Stamp)] = struct{}{}
		}
	}
	for i := range lib.books {
		b := &lib.books[i]
		if b.LibraryID == libraryID && b.version.Stamp != "" && changes.Includes(b.Source) {
			keys[archive.LinkKey(b.version.Stamp)] = struct{}{}
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	linked := make(scan.Changes)
	for i := range lib.books {
		b := &lib.books[i]
		if b.LibraryID != libraryID {
			continue
		}
		if _, ok := keys[archive.LinkKey(b.version.Stamp)]; ok && !changes.Includes(b.Source) {
			linked[b.Source] = struct{}{}
		}
	}
	return linked, keys
}
