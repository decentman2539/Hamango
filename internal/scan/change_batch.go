package scan

import (
	"io/fs"
	"slices"
)

// ChangeBatch collects library-relative files and subtrees. Callers serialize
// access on the watcher loop or under the scheduler's per-library lock.
type ChangeBatch struct {
	paths Changes
	full  bool
}

func (b *ChangeBatch) Add(paths ...string) {
	const maxPaths = 4096
	if b.full {
		return
	}
	if b.paths == nil {
		b.paths = make(Changes)
	}
	for _, name := range paths {
		if !fs.ValidPath(name) || name == "." {
			b.Reconcile()
			return
		}
		b.paths[name] = struct{}{}
		if len(b.paths) > maxPaths {
			b.Reconcile()
			return
		}
	}
}

func (b *ChangeBatch) Reconcile() {
	b.paths = nil
	b.full = true
}

// Submit clears pending changes only after the scheduler accepts them.
func (b *ChangeBatch) Submit(start func([]string) error) error {
	if !b.full && len(b.paths) == 0 {
		return nil
	}
	paths := []string{"."}
	if !b.full {
		paths = make([]string, 0, len(b.paths))
		for name := range b.paths {
			paths = append(paths, name)
		}
		slices.Sort(paths)
	}
	if err := start(paths); err != nil {
		return err
	}
	*b = ChangeBatch{}
	return nil
}
