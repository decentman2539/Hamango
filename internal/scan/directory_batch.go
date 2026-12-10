package scan

import (
	"io/fs"
	"path"
	"slices"
)

// DirectoryBatch collects library-relative event paths on the watcher loop.
type DirectoryBatch struct {
	directories map[string]struct{}
	full        bool
}

func (b *DirectoryBatch) Add(paths ...string) {
	const maxDirectories = 256
	if b.full {
		return
	}
	if b.directories == nil {
		b.directories = make(map[string]struct{})
	}
	for _, name := range paths {
		dir := path.Dir(name)
		if !fs.ValidPath(name) || dir == "." {
			b.Reconcile()
			return
		}
		b.directories[dir] = struct{}{}
		if len(b.directories) > maxDirectories {
			b.Reconcile()
			return
		}
	}
}

func (b *DirectoryBatch) Reconcile() {
	b.directories = nil
	b.full = true
}

// Submit clears pending directories only after the scheduler accepts them.
func (b *DirectoryBatch) Submit(start func([]string) error) error {
	if !b.full && len(b.directories) == 0 {
		return nil
	}
	directories := []string{"."}
	if !b.full {
		directories = make([]string, 0, len(b.directories))
		for dir := range b.directories {
			directories = append(directories, dir)
		}
		slices.Sort(directories)
	}
	if err := start(directories); err != nil {
		return err
	}
	*b = DirectoryBatch{}
	return nil
}
