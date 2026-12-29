package scan

import (
	"io/fs"
	"slices"
)

// ChangeBatch collects library-relative files and subtrees. Callers serialize
// access on the watcher loop or under the scheduler's per-library lock.
type ChangeBatch struct {
	paths   Changes
	full    bool
	ordered []string // Retained only when a busy scheduler rejects submission.
}

func (b *ChangeBatch) Add(paths ...string) {
	const maxPaths = 4096
	if b.full || len(paths) == 0 {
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
		if len(b.paths) == maxPaths && b.paths.Includes(name) {
			continue
		}
		b.paths[name] = struct{}{}
		if len(b.paths) > maxPaths {
			// A rename can arrive after thousands of notifications for
			// descendants that are already covered by that subtree.
			b.paths.compact()
			b.ordered = nil
			if len(b.paths) > maxPaths {
				b.Reconcile()
				return
			}
		}
	}
}

func (b *ChangeBatch) Reconcile() {
	*b = ChangeBatch{full: true}
}

// Covered removes scheduled retries claimed by a newly accepted live job.
// The caller serializes this with submission; later writes are a new batch.
func (b *ChangeBatch) Covered(paths []string) {
	if len(paths) == 1 && paths[0] == "." {
		*b = ChangeBatch{}
		return
	}
	if len(b.paths) == 0 {
		return
	}
	covered := make(Changes, len(paths))
	for _, name := range paths {
		covered[name] = struct{}{}
	}
	for name := range b.paths {
		if covered.Includes(name) {
			delete(b.paths, name)
			b.ordered = nil
		}
	}
	if len(b.paths) == 0 {
		b.paths = nil
	}
}

// Submit offers a read-only snapshot and clears pending changes only after
// acceptance. Add can only grow the set or explicitly invalidate the snapshot.
func (b *ChangeBatch) Submit(start func([]string) error) error {
	if !b.full && len(b.paths) == 0 {
		return nil
	}
	if b.full && b.ordered == nil {
		b.ordered = []string{"."}
	} else if !b.full && len(b.ordered) != len(b.paths) {
		b.ordered = make([]string, 0, len(b.paths))
		for name := range b.paths {
			b.ordered = append(b.ordered, name)
		}
		slices.Sort(b.ordered)
	}
	if err := start(b.ordered); err != nil {
		return err
	}
	*b = ChangeBatch{}
	return nil
}
