package reader

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testCovers(t *testing.T) *Covers {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	c, err := NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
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

func TestIndexBackfillYieldsToReading(t *testing.T) {
	b := newRenderBudget(8)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	started := make(chan renderPriority, 4)
	stop := make(chan struct{})
	defer close(stop)
	start := func(p renderPriority) {
		go func() {
			_, _ = b.run(ctx, "", p, func() ([]byte, error) {
				started <- p
				select {
				case <-stop:
				case <-ctx.Done():
				}
				return nil, nil
			})
		}()
		select {
		case got := <-started:
			if got != p {
				t.Fatalf("priority %d, want %d", got, p)
			}
		case <-ctx.Done():
			t.Fatalf("unused slots for priority %d", p)
		}
	}
	start(backfill)
	start(backfill)
	start(readingPage)
	short, release := context.WithTimeout(ctx, 30*time.Millisecond)
	defer release()
	if _, err := b.run(short, "", backfill, func() ([]byte, error) { return nil, nil }); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("index work passed the reader", err)
	}
}

func TestPreviewReusesWarmedPage(t *testing.T) {
	c := testCovers(t)
	ctx := context.Background()
	if err := c.WarmPreview(ctx, "testdata/jpeg-orientation.cbz", 2, "v1"); err != nil {
		t.Fatal(err)
	}
	if got, _, err := c.Preview(ctx, "missing", 2, "v1"); err != nil || len(got) == 0 {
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
		short, stop := context.WithTimeout(ctx, 20*time.Millisecond)
		err := b.acquireSlot(short, readingPage)
		stop()
		cancel()
		b.mu.Unlock()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("admitted an extra reader during %v: %v", requests, err)
		}
	}
}

func TestReadingUsesAvailableCPUs(t *testing.T) {
	for _, tc := range []struct {
		procs int
		quota string
		want  int
	}{
		{32, "max 100000", 32},
		{32, "850000 100000", 8},
		{3, "1600000 100000", 3},
		{32, "50000 100000", 1},
	} {
		b := newRenderBudget(availableCores(tc.procs, tc.quota))
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		b.mu.Lock()
		for i := range tc.want {
			if err := b.acquireSlot(ctx, readingPage); err != nil {
				t.Errorf("%+v: only admitted %d readers: %v", tc, i, err)
				break
			}
		}
		short, stop := context.WithTimeout(ctx, 20*time.Millisecond)
		if err := b.acquireSlot(short, readingPage); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%+v: exceeded the CPU allocation", tc)
		}
		stop()
		cancel()
		b.mu.Unlock()
	}
}

func TestPreviewQueueLeavesRoomForReading(t *testing.T) {
	b := newRenderBudget(8)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	for range 3 {
		if err := b.acquireSlot(ctx, foreground); err != nil {
			t.Fatal(err)
		}
	}
	// Neither immediate admission nor queue dispatch may consume all
	// capacity with previews. A page can still start without a release.
	short, stop := context.WithTimeout(ctx, 25*time.Millisecond)
	defer stop()
	if err := b.acquireSlot(short, foreground); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("fourth preview took the last reading slot: %v", err)
	}
	ready := make(chan struct{})
	b.cpu.previews.PushBack(renderWaiter{2, ready})
	if err := b.acquireSlot(ctx, readingPage); err != nil {
		t.Fatal(err)
	}
	b.cpu.release(1) // page finished
	select {
	case <-ready:
		t.Fatal("queued preview took the last reading slot")
	default:
	}
	b.cpu.release(2) // preview finished
	select {
	case <-ready:
	default:
		t.Fatal("preview did not resume")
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
	b.memory.limit = 144 << 20
	ctx := context.Background()
	if err := b.acquireDecode(ctx, foreground, 5000*5100*6); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	const path = "testdata/colors-avif.cbz"
	_, err := b.renderThumbnail(short, path, 1, foreground, nil)
	b.releaseDecode(5000 * 5100 * 6)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("AVIF bypassed exhausted decode budget: %v", err)
	}
	if _, err := b.renderThumbnail(ctx, path, 1, foreground, nil); err != nil {
		t.Fatal(err)
	}
}

func TestLargeJPEGAdmission(t *testing.T) {
	b := newRenderBudget(2)
	b.memory.limit = 144 << 20
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := b.acquireDecode(ctx, foreground, 3840*5495*6); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 20*time.Millisecond)
	defer stop()
	if err := b.acquireDecode(short, foreground, 3840*5495*6); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second large JPEG should wait until canceled: %v", err)
	}
	if err := b.acquireDecode(ctx, foreground, 1200*1800*6); err != nil {
		t.Fatal(err)
	}
	b.releaseDecode(1200 * 1800 * 6)
	b.releaseDecode(3840 * 5495 * 6)
	b.memory.limit = 1024 << 20
	for range 2 {
		if err := b.acquireDecode(ctx, foreground, 3840*5495*6); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPreviewRowWorkers(t *testing.T) {
	b := newRenderBudget(5) // two previews and a reserved reading slot
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _, err := b.runImage(ctx, "first", foreground, func(hooks previewHooks) ([]byte, bool, error) {
		if got := hooks.rowThreads(true); got != 2 {
			t.Fatalf("idle VP8 got %d workers", got)
		}
		return b.runImage(ctx, "second", foreground, func(other previewHooks) ([]byte, bool, error) {
			ready := make(chan struct{})
			b.cpu.previews.PushBack(renderWaiter{2, ready})
			blocked := b.memory.previews.PushBack(renderWaiter{1, make(chan struct{})})
			if hooks.rowThreads(true) != 2 {
				t.Error("VP8 yielded to a preview that would only wait for memory")
			}
			b.memory.previews.Remove(blocked)
			if hooks.rowThreads(true) != 1 || other.rowThreads(false) != 1 {
				t.Error("queued work did not reclaim both spare slots")
			}
			select {
			case <-ready:
			default:
				t.Fatal("queued preview did not start")
			}
			_, err := b.run(ctx, "reader", readingPage, func() ([]byte, error) { return nil, nil })
			b.cpu.release(2)
			if hooks.rowThreads(true) != 1 {
				t.Error("retry used a slot that had already been returned")
			}
			return nil, false, err
		})
	})
	if err != nil || b.cpu.used != 0 || b.pending != 0 {
		t.Fatalf("queued preview and reader: %v, slots %d, pending %d", err, b.cpu.used, b.pending)
	}
}

func TestAVIFWorkerLimit(t *testing.T) {
	for _, tc := range []struct {
		procs        int
		quota        string
		priority     renderPriority
		pixels, want int
	}{
		{4, "", foreground, 1_499_999, 1},
		{4, "", foreground, 1_500_000, 2},
		{8, "", foreground, 1024 * 1536, 2},
		{8, "", foreground, 1408 * 2048, 2},
		{8, "300000 100000", foreground, 1408 * 2048, 1},
		{4, "max 100000", foreground, 28000000, 2},
		{8, "400000 100000", foreground, 28000000, 2},
		{8, "250000 100000", foreground, 28000000, 1},
		{2, "max 100000", foreground, 28000000, 1},
		{4, "", foreground, 640 * 480, 1},
		{4, "", speculative, 28000000, 1},
		{4, "", backfill, 28000000, 1},
	} {
		b := newRenderBudget(availableCores(tc.procs, tc.quota))
		if got := b.avifThreads(tc.priority, tc.pixels); got != tc.want {
			t.Errorf("%+v: got %d workers", tc, got)
		}
	}
}

func TestLiveConcurrency(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(4)
	ctx := context.Background()
	l := Limits{Scan: 1, Thumbnails: 1, Transcodes: 1, Previews: 1}
	if err := c.SetLimits(ctx, l); err != nil {
		t.Fatal(err)
	}
	if c.ScanLimit() != 1 {
		t.Fatal("scan cap")
	}
	if err := c.AcquirePreview(ctx); err != nil {
		t.Fatal(err)
	}
	defer c.ReleasePreview()
	held, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if err := c.AcquirePreview(held); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	for _, p := range []renderPriority{foreground, readingPage} {
		_, err := c.budget.run(ctx, "first", p, func() ([]byte, error) {
			waiting, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
			defer cancel()
			return c.budget.run(waiting, "other", p, func() ([]byte, error) { return nil, nil })
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(p, err)
		}
	}
	l.Previews = 2
	done := make(chan error, 1)
	go func() { done <- c.AcquirePreview(ctx) }()
	if err := c.SetLimits(ctx, l); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
		c.ReleasePreview()
	case <-time.After(time.Second):
		t.Fatal("new limit did not wake waiter")
	}
	bad := l
	bad.Thumbnails = 5
	if err := c.SetLimits(ctx, bad); !errors.Is(err, ErrLimits) {
		t.Fatal(err)
	}
	again, err := NewCovers(c.db)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	// Reopening uses the host's real quota, not the four simulated cores.
	got := again.Concurrency()
	if got.Threads == 1 {
		l.Previews = 1
	}
	if got.Limits != l {
		t.Fatal(got)
	}
}
