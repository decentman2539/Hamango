package scan

import (
	"context"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
	"mangagopher/internal/archive"
)

// WatchDirectory batches notifications for a library until ctx is canceled.
func WatchDirectory(ctx context.Context, root string, submit func([]string) error) error {
	return watchDirectory(ctx, root, submit, nil)
}

func watchDirectory(ctx context.Context, root string, submit func([]string) error, ready chan<- struct{}) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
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
	if err := addTree(root); err != nil {
		return err
	}
	if ready != nil {
		close(ready)
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var batch DirectoryBatch
	var lastEvent time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-watcher.Events:
			if !ok {
				return nil
			}
			if archive.FilesystemMetadata(filepath.Base(event.Name)) {
				continue
			}
			if event.Has(fsnotify.Create) || event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename) {
				// Refresh registrations when a directory tree is added or moved.
				if !archive.Supported(event.Name) {
					lastEvent = time.Now()
					batch.Reconcile()
					_ = addTree(root)
					continue
				}
			}
			if archive.Supported(event.Name) {
				lastEvent = time.Now()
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
			_ = addTree(root)
		case now := <-ticker.C:
			if now.Sub(lastEvent) >= 500*time.Millisecond {
				_ = batch.Submit(submit)
			}
		}
	}
}
