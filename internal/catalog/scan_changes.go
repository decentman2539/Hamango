package catalog

import (
	"slices"
	"strings"

	"hamango/internal/archive"
	"hamango/internal/scan"
)

// A removed subtree has no on-disk entries left. Its index interval
// still identifies exactly the old volumes to remove or match as moves.
func (lib *Library) selectedSlots(group []int, changes scan.Changes, directories []string) []int {
	if changes == nil && (len(directories) == 0 || slices.Contains(directories, ".")) {
		return group
	}
	var selected []int
	add := func(name string) {
		start := lib.pathPosition(group, name)
		for _, slot := range group[start:] {
			path := lib.books[slot].Source
			if path != name && !strings.HasPrefix(path, name+"/") {
				break
			}
			selected = append(selected, slot)
		}
	}
	for name := range changes {
		add(name)
	}
	for _, dir := range directories {
		add(dir)
	}
	if len(changes)+len(directories) > 1 {
		slices.SortFunc(selected, func(a, b int) int { return compareScanPaths(lib.books[a].Source, lib.books[b].Source) })
		selected = slices.Compact(selected)
	}
	return selected
}

// Under scanMu, recheck only the additional names sharing a changed inode.
func (lib *Library) filesChanged(walker scan.Walker, source Source, changes scan.Changes) ([]scan.File, int, error) {
	files, count, err := walker.FilesChanged(source.Path, changes)
	if err != nil {
		return nil, count, err
	}
	linked, keys := lib.linkedChanges(source.ID, changes, files)
	if len(linked) == 0 {
		return files, count, nil
	}
	extra, n, err := walker.FilesChanged(source.Path, linked)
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
	for _, i := range lib.selectedSlots(lib.order[libraryID], changes, nil) {
		if stamp := lib.books[i].version.Stamp; stamp != "" {
			keys[archive.LinkKey(stamp)] = struct{}{}
		}
	}
	linked := make(scan.Changes)
	for key := range keys {
		for _, id := range lib.links.ids(key) {
			b := &lib.books[lib.byID[id]]
			if b.LibraryID == libraryID && !changes.Includes(b.Source) {
				linked[b.Source] = struct{}{}
			}
		}
	}
	return linked, keys
}
