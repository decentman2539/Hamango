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
		}, ready, false)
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

func TestWatcherRecoversUnavailableRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "library.cbz")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	batches := make(chan []string, 4)
	done := make(chan error, 1)
	ready := make(chan struct{})
	go func() {
		done <- watchDirectory(ctx, root, func(dirs []string) error {
			batches <- dirs
			return nil
		}, ready, false)
	}()
	select {
	case err := <-done:
		t.Fatalf("watcher exited while root was offline: %v", err)
	case dirs := <-batches:
		t.Fatalf("scan submitted while offline: %v", dirs)
	case <-time.After(350 * time.Millisecond):
	}
	for i := 0; i < 2; i++ {
		if err := os.MkdirAll(filepath.Join(root, "series"), 0700); err != nil {
			t.Fatal(err)
		}
		select {
		case dirs := <-batches:
			if !reflect.DeepEqual(dirs, []string{"."}) {
				t.Fatalf("recovery batch = %v", dirs)
			}
		case <-ctx.Done():
			t.Fatal("missing recovery scan")
		}
		if err := os.WriteFile(filepath.Join(root, "series", "one.cbz"), []byte("sample"), 0600); err != nil {
			t.Fatal(err)
		}
		select {
		case dirs := <-batches:
			if !reflect.DeepEqual(dirs, []string{"series"}) {
				t.Fatalf("change batch = %v", dirs)
			}
		case <-ctx.Done():
			t.Fatal("missing directory scan after recovery")
		}
		if i == 0 {
			if err := os.Rename(root, root+".offline"); err != nil {
				t.Fatal(err)
			}
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestWatcherIgnoresTemporaryFileCreation(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ready := make(chan struct{})
	batches := make(chan []string, 1)
	done := make(chan error, 1)
	go func() {
		done <- watchDirectory(ctx, root, func(dirs []string) error {
			select {
			case batches <- dirs:
			case <-ctx.Done():
			}
			return nil
		}, ready, false)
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
	if err := os.WriteFile(filepath.Join(root, "download.part"), []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case dirs := <-batches:
		t.Fatalf("temporary file triggered a scan: %v", dirs)
	case <-time.After(600 * time.Millisecond):
	}
	if err := os.Mkdir(filepath.Join(root, "series.cbz"), 0700); err != nil {
		t.Fatal(err)
	}
	select {
	case dirs := <-batches:
		if !reflect.DeepEqual(dirs, []string{"."}) {
			t.Fatalf("new directory batch = %v", dirs)
		}
	case <-ctx.Done():
		t.Fatal("new directory did not trigger reconciliation")
	}
	if err := os.WriteFile(filepath.Join(root, "series.cbz", "one.cbz"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case dirs := <-batches:
		if !reflect.DeepEqual(dirs, []string{"series.cbz"}) {
			t.Fatalf("archive batch = %v", dirs)
		}
	case <-ctx.Done():
		t.Fatal("directory with archive suffix was not watched")
	}
}
