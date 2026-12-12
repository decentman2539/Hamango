package reader

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testCovers(t *testing.T) *Covers {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	c, err := NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRenderBudget(t *testing.T) {
	b := newRenderBudget(2)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	release := make(chan struct{})
	var calls atomic.Int32
	running := make(chan struct{}, 2)
	generate := func() ([]byte, error) {
		calls.Add(1)
		running <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return []byte("ok"), nil
	}
	var wg sync.WaitGroup
	start := func(key string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := b.run(ctx, key, foreground, generate); err != nil {
				t.Error(err)
			}
		}()
	}
	start("page")
	select {
	case <-running:
	case <-ctx.Done():
		t.Fatal("first job never started")
	}
	if _, err := b.run(ctx, "other", speculative, generate); !errors.Is(err, errBusy) {
		t.Fatalf("prefetch during foreground: %v", err)
	}
	short, stop := context.WithTimeout(ctx, 30*time.Millisecond)
	defer stop()
	if _, err := b.run(short, "page", foreground, generate); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("duplicate waiter should cancel: %v", err)
	}
	start("cover")
	select {
	case <-running:
	case <-ctx.Done():
		t.Fatal("unused foreground slot")
	}
	short2, stop2 := context.WithTimeout(ctx, 30*time.Millisecond)
	defer stop2()
	if _, err := b.run(short2, "third", foreground, generate); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("unbounded concurrency: %v", err)
	}
	if _, err := b.run(short2, "background", backfill, generate); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("background cancellation: %v", err)
	}
	if calls.Load() != 2 {
		t.Errorf("generated %d images", calls.Load())
	}
	close(release)
	wg.Wait()
}

func TestPreviewReusesWarmedPage(t *testing.T) {
	c := testCovers(t)
	ctx := context.Background()
	if err := c.WarmPreview(ctx, "testdata/jpeg-orientation.cbz", 2, "v1"); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Preview(ctx, "missing", 2, "v1"); err != nil || len(got) == 0 {
		t.Fatal("cold after warmup", err)
	}
	if err := c.WarmPreview(ctx, "missing", 2, "v1"); err != nil {
		t.Fatal("cache hit reopened file", err)
	}
}

func TestLargeJPEGAdmission(t *testing.T) {
	b := newRenderBudget(2)
	b.jpegBytes = 144 << 20
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := b.acquireJPEG(ctx, 3840*5495); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 20*time.Millisecond)
	defer stop()
	if err := b.acquireJPEG(short, 3840*5495); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second large JPEG should wait until canceled: %v", err)
	}
	if err := b.acquireJPEG(ctx, 1200*1800); err != nil {
		t.Fatal(err)
	}
	b.releaseJPEG(1200 * 1800)
	b.releaseJPEG(3840 * 5495)
	b.jpegBytes = 1024 << 20
	for range 2 {
		if err := b.acquireJPEG(ctx, 3840*5495); err != nil {
			t.Fatal(err)
		}
	}
}
