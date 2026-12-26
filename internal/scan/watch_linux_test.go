package scan

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestWatcherSubmitsBothMovePaths(t *testing.T) {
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
		}, ready, false, nil)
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
		if !reflect.DeepEqual(dirs, []string{"new/one.cbz", "old/one.cbz"}) {
			t.Fatalf("move paths = %v", dirs)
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
		}, ready, false, nil)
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
			if !reflect.DeepEqual(dirs, []string{"series/one.cbz"}) {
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
		}, ready, false, nil)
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
		if !reflect.DeepEqual(dirs, []string{"series.cbz"}) {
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
		if !reflect.DeepEqual(dirs, []string{"series.cbz/one.cbz"}) {
			t.Fatalf("archive batch = %v", dirs)
		}
	case <-ctx.Done():
		t.Fatal("directory with archive suffix was not watched")
	}
}

func TestWatcherFollowsMovedAndReplacedSubtrees(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "old")
	moved := filepath.Join(root, "moved")
	out := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(filepath.Join(old, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	ready := make(chan struct{})
	done := make(chan error, 1)
	batches := make(chan []string, 4)
	go func() {
		done <- watchDirectory(ctx, root, func(names []string) error {
			select {
			case batches <- names:
			case <-ctx.Done():
			}
			return nil
		}, ready, false, nil)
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
	expect := func(want ...string) {
		t.Helper()
		select {
		case got := <-batches:
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("watch paths = %v, want %v", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("missed %v", want)
		}
	}
	write := func(dir, name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("page"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	expect("moved", "old")
	write(moved, "one.cbz")
	write(moved, "nested/two.cbz")
	expect("moved/nested/two.cbz", "moved/one.cbz")
	if err := os.Rename(moved, out); err != nil {
		t.Fatal(err)
	}
	expect("moved")
	write(out, "nested/stale.cbz")
	write(root, "probe.cbz")
	expect("probe.cbz")
	if err := os.MkdirAll(filepath.Join(moved, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	expect("moved")
	write(moved, "nested/fresh.cbz")
	expect("moved/nested/fresh.cbz")
}

func TestScheduledNotificationsKeepIndividualPaths(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	paths := make(chan string, 100)
	done := make(chan error, 1)
	go func() {
		done <- WatchLibrary(ctx, root, false, nil, func(name string) { paths <- name })
	}()
	wait := func(name string) {
		t.Helper()
		for {
			select {
			case p := <-paths:
				if p == name {
					return
				}
				if p == "." {
					t.Fatal("unexpected full walk", name)
				}
			case <-ctx.Done():
				t.Fatal("missed", name)
			case err := <-done:
				t.Fatal(err)
			}
		}
	}
	wait(".")
	for _, name := range []string{"one.cbz", "new", "new/page.cbz"} {
		file := filepath.Join(root, name)
		if name == "new" {
			if err := os.Mkdir(file, 0700); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(file, []byte("a"), 0600); err != nil {
			t.Fatal(err)
		}
		wait(name)
	}
	if err := os.Rename(filepath.Join(root, "one.cbz"), filepath.Join(root, "new", "two.cbz")); err != nil {
		t.Fatal(err)
	}
	wait("one.cbz")
	wait("new/two.cbz")
	if err := os.RemoveAll(filepath.Join(root, "new")); err != nil {
		t.Fatal(err)
	}
	wait("new")
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
