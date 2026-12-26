package scan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
	"hamango/internal/archive"
)

// WatchLibrary shares one OS subscription between live scanning (submit)
// and scheduled scanning (changed). "." starts a new baseline whenever
// monitoring is established or continuity is lost.
func WatchLibrary(ctx context.Context, root string, reconcile bool, submit func([]string) error, changed func(string)) error {
	return watchDirectory(ctx, root, submit, nil, reconcile, changed)
}

func watchDirectory(ctx context.Context, root string, submit func([]string) error, ready chan<- struct{}, reconcile bool, changed func(string)) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	recovering := reconcile
	for {
		err := watchTree(ctx, root, submit, &ready, recovering, changed)
		if ctx.Err() != nil {
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if changed != nil && !recovering {
			changed(".")
		}
		recovering = true
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
}

func watchTree(ctx context.Context, path string, submit func([]string) error, ready *chan<- struct{}, recovering bool, changed func(string)) error {
	root, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer watcher.Close()
	trees := make(map[string]bool)
	addTree := func(start string) error {
		return filepath.WalkDir(start, func(path string, entry fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// A disappearing child must not stop registration of its siblings.
			if path != root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if !entry.IsDir() {
				return nil
			}
			if archive.FilesystemMetadata(entry.Name()) && path != root {
				return filepath.SkipDir
			}
			if err := watcher.Add(path); err != nil {
				if path != root && errors.Is(err, fs.ErrNotExist) {
					return filepath.SkipDir
				}
				return err
			}
			trees[path] = true
			return nil
		})
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !rootInfo.IsDir() {
		return fs.ErrNotExist
	}
	if err := addTree(root); err != nil {
		return err
	}
	if changed != nil {
		changed(".")
	}
	if *ready != nil {
		close(*ready)
		*ready = nil
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	const quietPeriod = 250 * time.Millisecond
	var batch, pendingTrees ChangeBatch
	var detach bool
	notify := func(name string) {
		if changed != nil {
			changed(name)
		}
		if submit != nil {
			batch.Add(name)
		}
	}
	// Wait for the rename sequence (including MOVE_SELF) to settle before
	// installing watches at the new location. Otherwise the old watch can
	// remove the new one because they refer to the same inode.
	rebind := func(names []string) error {
		changes, err := ChangedPaths(names)
		if err != nil {
			return err
		}
		if detach {
			for dir := range trees {
				relative, err := filepath.Rel(root, dir)
				if err != nil {
					return err
				}
				if changes.Includes(filepath.ToSlash(relative)) {
					// fsnotify may already have discarded the watch itself.
					_ = watcher.Remove(dir)
					delete(trees, dir)
				}
			}
			detach = false
		}
		for name := range changes {
			if err := addTree(filepath.Join(root, filepath.FromSlash(name))); err != nil {
				return err
			}
		}
		// Publishing only after registration covers writes during the walk.
		for name := range changes {
			notify(name)
		}
		return nil
	}
	var flush *time.Timer
	var flushAt <-chan time.Time
	defer func() {
		if flush != nil {
			flush.Stop()
		}
	}()
	scheduleFlush := func() {
		if flush == nil {
			flush = time.NewTimer(quietPeriod)
		} else {
			// Go 1.22 timers can leave a tick waiting on the channel.
			if !flush.Stop() && flushAt != nil {
				<-flush.C
			}
			flush.Reset(quietPeriod)
		}
		flushAt = flush.C
	}
	checkRoot := func() bool {
		current, err := os.Stat(path)
		return err == nil && os.SameFile(rootInfo, current)
	}
	if recovering && submit != nil {
		batch.Reconcile()
		scheduleFlush()
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-watcher.Events:
			if !ok {
				return nil
			}
			if event.Name == root && (event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename)) {
				return fs.ErrNotExist
			}
			if archive.FilesystemMetadata(filepath.Base(event.Name)) {
				continue
			}
			treeChanged := trees[event.Name] && (event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename))
			supported := archive.Supported(event.Name)
			if !treeChanged && !supported && !event.Has(fsnotify.Create) {
				continue
			}
			relative, err := filepath.Rel(root, event.Name)
			if err != nil {
				return err
			}
			name := filepath.ToSlash(relative)
			// Descendant events may still arrive under the old name after a
			// move. The pending subtree will be reconciled as a whole.
			if len(pendingTrees.paths) > 0 && pendingTrees.paths.Includes(name) {
				continue
			}
			if event.Has(fsnotify.Create) {
				info, err := os.Lstat(event.Name)
				if err == nil && info.IsDir() {
					treeChanged = true
				} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			}
			if treeChanged {
				detach = detach || trees[event.Name]
				pendingTrees.Add(name)
				if pendingTrees.full {
					return fsnotify.ErrEventOverflow
				}
				scheduleFlush()
			} else if supported {
				notify(name)
				if submit != nil && len(pendingTrees.paths) == 0 {
					scheduleFlush()
				}
			}
		case err, ok := <-watcher.Errors:
			if !ok {
				return nil
			}
			// A fresh subscription publishes a baseline after its entire tree
			// is installed, including directories missed during an overflow.
			return err
		case <-ticker.C:
			if !checkRoot() {
				return fs.ErrNotExist
			}
		case <-flushAt:
			flushAt = nil
			if !checkRoot() {
				return fs.ErrNotExist
			}
			if err := pendingTrees.Submit(rebind); err != nil {
				return err
			}
			if err := batch.Submit(submit); err != nil {
				scheduleFlush()
			}
		}
	}
}
