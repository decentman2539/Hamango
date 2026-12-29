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

func TestBackgroundLimits(t *testing.T) {
	for _, tc := range []struct {
		cores int
		want  Limits
	}{
		{1, Limits{1, 1, 1, 1}}, {3, Limits{2, 1, 2, 2}},
		{16, Limits{8, 4, 8, 8}}, {48, Limits{16, 12, 24, 24}},
	} {
		if got := defaults(tc.cores); got != tc.want {
			t.Errorf("%d threads: defaults=%+v want %+v", tc.cores, got, tc.want)
		}
	}
	b := newRenderBudget(8)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	b.applyLimits(Limits{1, 1, 1, 1}, false)
	// Low background limits must not consume foreground thumbnail capacity.
	if _, err := b.run(ctx, "", backfill, func() ([]byte, error) {
		return b.run(ctx, "", foreground, func() ([]byte, error) { return nil, nil })
	}); err != nil {
		t.Fatal("preview queued behind background images", err)
	}
}

func TestBackgroundUsesIdleCores(t *testing.T) {
	b := newRenderBudget(8)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	b.applyLimits(Limits{1, 8, 1, 1}, false)
	var start func() ([]byte, error)
	entered := 0
	start = func() ([]byte, error) {
		entered++
		if entered == 8 {
			return nil, nil
		}
		return b.run(ctx, "", backfill, start)
	}
	if _, err := b.run(ctx, "", backfill, start); err != nil {
		t.Fatalf("only %d of 8 idle cores used: %v", entered, err)
	}
}

func TestIndexBackfillYieldsToReading(t *testing.T) {
	b := newRenderBudget(8)
	b.applyLimits(Limits{Background: 4}, false)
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
	for range 3 {
		start(backfill)
	}
	// With three of eight slots occupied, a fourth single-threaded
	// decoder can start but a fifth would exceed the background share.
	assertBlocked := func() {
		t.Helper()
		short, release := context.WithTimeout(ctx, 30*time.Millisecond)
		defer release()
		if _, err := b.run(short, "", backfill, func() ([]byte, error) { return nil, nil }); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("unexpected index admission", err)
		}
	}
	if _, err := b.run(ctx, "", backfill, func() ([]byte, error) {
		assertBlocked()
		return nil, nil
	}); err != nil {
		t.Fatal("unused background slot", err)
	}
	start(readingPage)
	assertBlocked()
}

func TestIndexBackfillLeavesPreviewRoom(t *testing.T) {
	b := newRenderBudget(8)
	b.applyLimits(defaults(8), false)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	render := func() ([]byte, error) { return nil, nil }
	_, err := b.run(ctx, "", backfill, func() ([]byte, error) {
		b.applyLimits(Limits{Background: 1}, false)
		short, stop := context.WithTimeout(ctx, 30*time.Millisecond)
		defer stop()
		if _, err := b.run(short, "", backfill, render); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("exceeded reduced background limit", err)
		}
		return b.run(ctx, "", foreground, render)
	})
	if err != nil {
		t.Fatal("foreground preview could not start", err)
	}
}

func TestIndexBackfillSingleSlot(t *testing.T) {
	b := newRenderBudget(1)
	b.applyLimits(defaults(1), false)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var previewed atomic.Bool
	done := make(chan error, 1)
	_, err := b.run(ctx, "", backfill, func() ([]byte, error) {
		go func() {
			_, err := b.run(ctx, "", foreground, func() ([]byte, error) {
				previewed.Store(true)
				return nil, nil
			})
			done <- err
		}()
		for {
			b.mu.Lock()
			waiting := b.cpu.previews.Len() > 0
			b.mu.Unlock()
			if waiting || ctx.Err() != nil {
				return nil, ctx.Err()
			}
			time.Sleep(time.Millisecond)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	// The index loops straight to its next page. The waiting preview
	// must get the single job first, even before it wakes up.
	if _, err := b.run(ctx, "", backfill, func() ([]byte, error) {
		if !previewed.Load() {
			t.Error("index passed a waiting preview")
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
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
		if !hooks.hasReadWorker() {
			t.Fatal("idle cover cannot use its second slot during input")
		}
		reader := b.cpu.readers.PushBack(renderWaiter{1, make(chan struct{})})
		if hooks.hasReadWorker() {
			t.Error("started JPEG verifier ahead of a waiting reader")
		}
		b.cpu.readers.Remove(reader)
		if got := hooks.rowThreads(true); got != 2 {
			t.Fatalf("idle VP8 got %d workers", got)
		}
		return b.runImage(ctx, "second", foreground, func(other previewHooks) ([]byte, bool, error) {
			ready := make(chan struct{})
			b.cpu.previews.PushBack(renderWaiter{2, ready})
			blocked := b.memory.previews.PushBack(renderWaiter{1, make(chan struct{})})
			if hooks.hasReadWorker() || other.hasReadWorker() {
				t.Error("started JPEG verifier ahead of a waiting preview")
			}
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
			if hooks.hasReadWorker() || other.hasReadWorker() {
				t.Error("JPEG retry used a returned slot")
			}
			if hooks.rowThreads(true) != 1 {
				t.Error("retry used a slot that had already been returned")
			}
			// A strip cover can try another page in the same job after
			// returning a worker during the opening JPEG.
			if b.avifThreads(foreground, 2048*1536, hooks.rowThreads) != 1 {
				t.Error("AVIF replacement used the opening page's returned slot")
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
		if got := b.avifThreads(tc.priority, tc.pixels, nil); got != tc.want {
			t.Errorf("%+v: got %d workers", tc, got)
		}
	}
}

func TestLiveConcurrency(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(4)
	ctx := context.Background()
	l := Limits{Scan: 1, Background: 1, Transcodes: 1, Previews: 1}
	if err := c.SetLimits(ctx, l, false); err != nil {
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
	for _, p := range []renderPriority{backfill, readingPage} {
		_, err := c.budget.run(ctx, "first", p, func() ([]byte, error) {
			waiting, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
			defer cancel()
			return c.budget.run(waiting, "other", p, func() ([]byte, error) { return nil, nil })
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(p, err)
		}
	}
	resume, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	if _, err := c.budget.run(resume, "index", backfill, func() ([]byte, error) { return nil, nil }); err != nil {
		t.Fatal("canceled waiters blocked indexing", err)
	}
	l.Previews = 2
	done := make(chan error, 1)
	go func() { done <- c.AcquirePreview(ctx) }()
	if err := c.SetLimits(ctx, l, false); err != nil {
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
	bad.Background = 5
	if err := c.SetLimits(ctx, bad, false); !errors.Is(err, ErrLimits) {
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

func TestMigrateBackgroundLimits(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(16)
	if _, err := c.db.Exec(`DROP TABLE concurrency_limits;
 CREATE TABLE concurrency_limits (id INTEGER PRIMARY KEY, scan INTEGER NOT NULL, thumbnails INTEGER NOT NULL, transcodes INTEGER NOT NULL, previews INTEGER NOT NULL);
 INSERT INTO concurrency_limits VALUES(1,6,11,7,3)`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := c.loadLimits(); err != nil {
			t.Fatal(err)
		}
		cfg := c.Concurrency()
		if cfg.Automatic || cfg.Effective != cfg.Limits || cfg.Limits != (Limits{6, 11, 7, 3}) || cfg.Maximum != (Limits{16, 16, 16, 16}) || cfg.Defaults != (Limits{8, 4, 8, 8}) {
			t.Fatal(cfg)
		}
	}
	if err := c.SetLimits(context.Background(), c.Concurrency().Defaults, false); err != nil {
		t.Fatal(err)
	}
	if err := c.loadLimits(); err != nil || c.Concurrency().Limits != defaults(16) {
		t.Fatal(err, c.Concurrency())
	}
}
func TestWarmBatchParallel(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(8)
	c.budget.applyLimits(Limits{Background: 3}, false)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var entered atomic.Int32
	three := make(chan struct{})
	c.BindCoverSource(func(string, int, int) (string, string, int, int, []int, string) {
		if entered.Add(1) == 3 {
			close(three)
		}
		select {
		case <-three:
		case <-ctx.Done():
		}
		return "", "", 0, 0, nil, ""
	})
	c.WarmBatch(ctx, map[string]struct{}{"a": {}, "b": {}, "c": {}}, nil)
	if ctx.Err() != nil || entered.Load() != 3 {
		t.Fatal("cover preheating is still serial", entered.Load())
	}
}
