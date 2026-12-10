package scan

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestWatcherSubmitsBothMoveDirectories(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"old", "new"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(root, "old", "one.cbz")
	if err := os.WriteFile(source, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	ready := make(chan struct{})
	done := make(chan error, 1)
	batches := make(chan []string, 1)
	go func() {
		done <- watchDirectory(ctx, root, func(dirs []string) error {
			select {
			case batches <- dirs:
			case <-ctx.Done():
			}
			return nil
		}, ready)
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("watcher did not start")
	}
	if err := os.Rename(source, filepath.Join(root, "new", "one.cbz")); err != nil {
		t.Fatal(err)
	}
	select {
	case dirs := <-batches:
		if !reflect.DeepEqual(dirs, []string{"new", "old"}) {
			t.Fatalf("move directories = %v", dirs)
		}
	case <-ctx.Done():
		t.Fatal("move did not submit a batch")
	}
}
