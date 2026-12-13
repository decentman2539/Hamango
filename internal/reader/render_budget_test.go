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

func TestFourCoreReadingAndPreviewSlots(t *testing.T) {
	for _, requests := range [][]renderPriority{
		{readingPage, readingPage, readingPage, readingPage},
		{foreground, readingPage, readingPage},
		{foreground, foreground},
	} {
		b := newRenderBudget(4)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		b.mu.Lock()
		for _, priority := range requests {
			if err := b.acquireSlot(ctx, priority); err != nil {
				cancel()
				b.mu.Unlock()
				t.Fatalf("idle cores with %v: %v", requests, err)
			}
		}
		cancel()
		err := b.acquireSlot(ctx, readingPage)
		b.mu.Unlock()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("admitted an extra reader during %v: %v", requests, err)
		}
	}
}

func TestReadingOvertakesPreviewsWithoutStarvingThem(t *testing.T) {
	b := newRenderBudget(1)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	started := make(chan string, 8)
	unblock := make(chan struct{})
	var wg sync.WaitGroup
	queue := func(key string, priority renderPriority) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := b.run(ctx, key, priority, func() ([]byte, error) {
				started <- key
				if key == "running" {
					select {
					case <-unblock:
					case <-ctx.Done():
					}
				}
				return nil, nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
		for {
			b.mu.Lock()
			queued := b.jobs[key] != nil
			b.mu.Unlock()
			if queued {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("%s never queued", key)
			case <-time.After(time.Millisecond):
			}
		}
	}
	queue("running", foreground)
	queue("preview1", foreground)
	queue("preview2", foreground)
	for _, key := range []string{"read1", "read2", "read3", "read4"} {
		queue(key, readingPage)
	}
	close(unblock)
	wg.Wait()
	close(started)
	for _, want := range []string{"running", "read1", "read2", "read3", "preview1", "read4", "preview2"} {
		if got := <-started; got != want {
			t.Fatalf("started %q, want %q", got, want)
		}
	}
}

func TestAVIFWaitsForLargeJPEG(t *testing.T) {
	b := newRenderBudget(2)
	b.decodeBytes = 144 << 20
	ctx := context.Background()
	if err := b.acquireDecode(ctx, 5000*5100*6); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	const path = "testdata/colors-avif.cbz"
	_, err := b.renderCover(short, path, 1, foreground)
	b.releaseDecode(5000 * 5100 * 6)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("AVIF bypassed exhausted decode budget: %v", err)
	}
	if _, err := b.renderCover(ctx, path, 1, foreground); err != nil {
		t.Fatal(err)
	}
}

func TestLargeJPEGAdmission(t *testing.T) {
	b := newRenderBudget(2)
	b.decodeBytes = 144 << 20
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := b.acquireDecode(ctx, 3840*5495*6); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 20*time.Millisecond)
	defer stop()
	if err := b.acquireDecode(short, 3840*5495*6); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second large JPEG should wait until canceled: %v", err)
	}
	if err := b.acquireDecode(ctx, 1200*1800*6); err != nil {
		t.Fatal(err)
	}
	b.releaseDecode(1200 * 1800 * 6)
	b.releaseDecode(3840 * 5495 * 6)
	b.decodeBytes = 1024 << 20
	for range 2 {
		if err := b.acquireDecode(ctx, 3840*5495*6); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAVIFWorkerLimit(t *testing.T) {
	for _, tc := range []struct {
		procs        int
		quota        string
		priority     renderPriority
		pixels, want int
	}{
		{4, "max 100000", foreground, 28000000, 2},
		{8, "400000 100000", foreground, 28000000, 2},
		{8, "250000 100000", foreground, 28000000, 1},
		{2, "max 100000", foreground, 28000000, 1},
		{4, "", foreground, 640 * 480, 1},
		{4, "", speculative, 28000000, 1},
		{4, "", backfill, 28000000, 1},
	} {
		b := renderBudget{cores: availableCores(tc.procs, tc.quota)}
		if got := b.avifThreads(tc.priority, tc.pixels); got != tc.want {
			t.Errorf("%+v: got %d workers", tc, got)
		}
	}
}
