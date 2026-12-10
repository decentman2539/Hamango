package scan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
	"mangagopher/internal/archive"
)

// WatchDirectory batches notifications for a library until ctx is canceled.
func WatchDirectory(ctx context.Context, root string, reconcile bool, submit func([]string) error) error {
	return watchDirectory(ctx, root, submit, nil, reconcile)
}

func watchDirectory(ctx context.Context, root string, submit func([]string) error, ready chan<- struct{}, reconcile bool) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	recovering := reconcile
	for {
		err := watchTree(ctx, root, submit, &ready, recovering)
		if ctx.Err() != nil {
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		recovering = true
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func watchTree(ctx context.Context, path string, submit func([]string) error, ready *chan<- struct{}, recovering bool) error {
	root, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer watcher.Close()
	addTree := func(root string) error {
		return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !entry.IsDir() {
				return nil
			}
			if archive.FilesystemMetadata(entry.Name()) && path != root {
				return filepath.SkipDir
			}
			return watcher.Add(path)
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
	if *ready != nil {
		close(*ready)
		*ready = nil
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	const quietPeriod = 250 * time.Millisecond
	var batch DirectoryBatch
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
	if recovering {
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
			if event.Has(fsnotify.Create) || event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename) {
				// Refresh registrations when a directory tree is added or moved.
				if !archive.Supported(event.Name) {
					if event.Has(fsnotify.Create) && !event.Has(fsnotify.Remove) && !event.Has(fsnotify.Rename) {
						info, err := os.Lstat(event.Name)
						if err == nil && !info.IsDir() {
							continue
						}
					}
					scheduleFlush()
					batch.Reconcile()
					_ = addTree(root)
					continue
				}
			}
			if archive.Supported(event.Name) {
				scheduleFlush()
				if relative, err := filepath.Rel(root, event.Name); err == nil {
					batch.Add(filepath.ToSlash(relative))
				} else {
					batch.Reconcile()
				}
			}
		case _, ok := <-watcher.Errors:
			if !ok {
				return nil
			}
			batch.Reconcile()
			scheduleFlush()
			_ = addTree(root)
		case <-ticker.C:
			if !checkRoot() {
				return fs.ErrNotExist
			}
		case <-flushAt:
			flushAt = nil
			if !checkRoot() {
				return fs.ErrNotExist
			}
			if err := batch.Submit(submit); err != nil {
				scheduleFlush()
			}
		}
	}
}
