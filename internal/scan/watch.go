package scan

import (
	"context"
	"errors"
	"io"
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

// Registration needs only directory names, not sorted entries or a complete
// path per archive. Close each parent before opening any of its children.
func watchChildren(ctx context.Context, dir string, pending []string) ([]string, error) {
	f, err := os.Open(dir)
	if err != nil {
		return pending, err
	}
	defer f.Close()
	for ctx.Err() == nil {
		entries, err := f.ReadDir(256)
		for _, entry := range entries {
			if entry.IsDir() && !archive.FilesystemMetadata(entry.Name()) {
				pending = append(pending, filepath.Join(dir, entry.Name()))
			}
		}
		if err == io.EOF {
			return pending, nil
		}
		if err != nil {
			return pending, err
		}
	}
	return pending, ctx.Err()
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
		pending := []string{start}
		for len(pending) > 0 {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			dir := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			// A pending directory may have disappeared or become a link.
			if dir != root {
				info, err := os.Lstat(dir)
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					return err
				}
				if !info.IsDir() || archive.FilesystemMetadata(info.Name()) {
					continue
				}
			}
			err := watcher.Add(dir)
			if err == nil {
				trees[dir] = true
				pending, err = watchChildren(ctx, dir, pending)
			}
			if err != nil && (dir == root || !errors.Is(err, fs.ErrNotExist)) {
				return err
			}
		}
		return nil
	}
	rootInfo, err := os.Lstat(root)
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
	var settleUntil time.Time
	defer func() {
		if flush != nil {
			flush.Stop()
		}
	}()
	scheduleFlush := func(delay time.Duration) {
		if flush == nil {
			flush = time.NewTimer(delay)
		} else {
			// Go 1.22 timers can leave a tick waiting on the channel.
			if !flush.Stop() && flushAt != nil {
				<-flush.C
			}
			flush.Reset(delay)
		}
		flushAt = flush.C
	}
	checkRoot := func() bool {
		current, err := os.Stat(path)
		return err == nil && os.SameFile(rootInfo, current)
	}
	if recovering && submit != nil {
		batch.Reconcile()
		scheduleFlush(quietPeriod)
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
			if len(pendingTrees.paths) > 0 {
				// Install watches on time even during a download, but do not
				// publish the batch until the latest archive write settles.
				if submit != nil && supported && !treeChanged {
					settleUntil = time.Now().Add(quietPeriod)
				}
				// Descendants may still arrive under the old name. The
				// pending subtree will be reconciled as a whole.
				if pendingTrees.paths.Includes(name) {
					continue
				}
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
				scheduleFlush(quietPeriod)
			} else if supported {
				notify(name)
				if submit != nil && len(pendingTrees.paths) == 0 {
					scheduleFlush(quietPeriod)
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
			if delay := time.Until(settleUntil); delay > 0 {
				scheduleFlush(delay)
				continue
			}
			if err := batch.Submit(submit); err != nil {
				scheduleFlush(quietPeriod)
			}
		}
	}
}
