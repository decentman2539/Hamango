package reader

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"hamango/internal/scan"
)

func TestAdaptiveIOFeedback(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(16)
	if err := c.loadLimits(); err != nil {
		t.Fatal(err)
	}
	upper := defaults(16)
	now := time.Now()
	check := func(scan, background int) {
		t.Helper()
		got := c.Concurrency()
		want := Limits{scan, background, upper.Transcodes, upper.Previews}
		if !got.Automatic || got.Limits != upper || got.Effective != want || c.ScanLimit() != scan || c.BackgroundLimit() != background {
			t.Fatalf("got %+v, want automatic, configured %+v, effective %+v", got, upper, want)
		}
	}
	feed := func(count, bytes int, latency time.Duration) {
		for range count {
			now = now.Add(100 * time.Millisecond)
			c.budget.recordIO(now, latency, bytes, true)
		}
	}
	check(8, 4)
	// A sleeping disk may unblock a whole batch at once.
	feed(10, 0, time.Millisecond)
	for range 16 {
		c.budget.recordIO(now, 3*time.Second, 0, true)
	}
	feed(25, 0, time.Millisecond)
	feed(20, 512<<10, 25*time.Millisecond)
	check(8, 4)
	// Short cached reads should not hide sustained stalls.
	for range 15 {
		feed(1, 32<<10, 90*time.Millisecond)
		for range 100 {
			c.budget.recordIO(now, time.Microsecond, 4096, true)
		}
	}
	check(4, 2)
	end := c.BeginForegroundRead()
	if c.Concurrency().BackgroundReads != 1 {
		t.Fatal("reader lost priority")
	}
	end()
	if c.Concurrency().BackgroundReads != 2 {
		t.Fatal("reader restored the static cap")
	}
	feed(40, 0, 90*time.Millisecond)
	check(1, 1)
	now = now.Add(time.Hour)
	feed(20, 0, 200*time.Microsecond)
	check(1, 1)
	feed(35, 0, 200*time.Microsecond)
	check(2, 2)
	feed(350, 32<<10, time.Millisecond)
	check(8, 4)
}

func TestAutoScanYieldsWithOneReader(t *testing.T) {
	c := &Covers{budget: newRenderBudget(4)}
	b := c.budget
	b.applyLimits(defaults(4), true)
	end := c.BeginScan()
	// Each individual seek is well below the slow-read threshold, but
	// together they occupy virtually all of the single reader's time.
	now := time.Now()
	for i := 200; i >= 0; i-- {
		b.recordIO(now.Add(-time.Duration(i)*6*time.Millisecond), 6*time.Millisecond, 4096, true)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Millisecond)
	defer cancel()
	release, err := c.AcquireBackgroundRead(ctx)
	if release != nil {
		release()
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("single reader did not yield between archives: %v", err)
	}
	if err := b.acquireRead(context.Background(), speculative); err != nil {
		t.Fatal("waiting scan blocked image input", err)
	}
	b.releaseRead()
	if pauses, wait := end(); pauses != 1 || wait <= 0 {
		t.Fatalf("missing canceled wait in scan summary: pauses=%d wait=%v", pauses, wait)
	}
}

func TestScanPacingScalesWithSeeks(t *testing.T) {
	now := time.Now()
	sample := func(latency, interval time.Duration, size int) scanPacer {
		var p scanPacer
		for i := int(2 * time.Second / interval); i >= 0; i-- {
			p.rest = 0
			p.sample(now.Add(-time.Duration(i)*interval), latency, size)
		}
		return p
	}
	for _, p := range []scanPacer{
		sample(time.Millisecond, time.Millisecond, 4096),
		sample(20*time.Millisecond, 20*time.Millisecond, 0),
		sample(20*time.Millisecond, 20*time.Millisecond, 512<<10),
		sample(5*time.Millisecond, 20*time.Millisecond, 4096),
	} {
		if p.delay(now, false) > 0 {
			t.Fatal("fast, metadata, sequential or sparse reads were paced")
		}
	}
	p := sample(10*time.Millisecond, 10*time.Millisecond, 4096)
	slow := sample(30*time.Millisecond, 30*time.Millisecond, 4096)
	stalled := sample(120*time.Millisecond, 120*time.Millisecond, 4096)
	if stalled.delay(now, false) == 0 {
		t.Fatal("sustained heavy contention disabled pacing")
	}
	normal := p.delay(now, false)
	if normal <= 0 || slow.delay(now, false) <= 3*normal || p.delay(now, true) <= normal {
		t.Fatalf("expected extra headroom on slow or shared storage: normal=%v slow=%v interactive=%v", normal, slow.delay(now, false), p.delay(now, true))
	}
	if p.delay(now.Add(normal), false) > 0 {
		t.Fatal("already elapsed time was charged twice")
	}
	p.sample(now.Add(5*time.Second), 4*time.Second, 4096)
	if p.delay(now.Add(5*time.Second), true) > 0 {
		t.Fatal("one wake after idle should not engage pacing")
	}
}

func TestScanPacingResets(t *testing.T) {
	c := &Covers{budget: newRenderBudget(4)}
	b := c.budget
	b.applyLimits(defaults(4), true)
	now := time.Now()
	feed := func(catalog bool) {
		for range 130 {
			now = now.Add(10 * time.Millisecond)
			b.recordIO(now, 9*time.Millisecond, 4096, catalog)
		}
	}
	feed(true)
	end := c.BeginScan()
	feed(false)
	if b.pacer.delay(now, false) != 0 {
		t.Fatal("unrelated reads paced a new scan")
	}
	feed(true)
	if b.pacer.delay(now, true) > 80*time.Millisecond || b.pacer.delay(now, false) == 0 {
		t.Fatal("expected a bounded pause")
	}
	// Long gaps between seeks mean the device now has ample idle time.
	for range 24 {
		now = now.Add(100 * time.Millisecond)
		b.recordIO(now, 4*time.Millisecond, 4096, true)
	}
	if b.pacer.delay(now, false) > 0 {
		t.Fatal("pacing did not subside")
	}
	feed(true)
	end()
	if b.pacer.delay(now, false) > 0 {
		t.Fatal("scan ended with a pending delay")
	}
	defer c.BeginScan()()
	feed(true)
	b.applyLimits(defaults(4), false)
	feed(true)
	if b.pacer.delay(now, false) > 0 {
		t.Fatal("manual mode inherited or recreated a pause")
	}
}

func TestAdaptiveIOSettings(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(16)
	ctx := context.Background()
	upper := Limits{6, 3, 4, 5}
	for _, auto := range []bool{true, false} {
		if err := c.SetLimits(ctx, upper, auto); err != nil {
			t.Fatal(err)
		}
		if err := c.loadLimits(); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		for range 40 {
			now = now.Add(150 * time.Millisecond)
			c.budget.recordIO(now, 120*time.Millisecond, 4096, true)
		}
		got := c.Concurrency()
		if got.Automatic != auto || got.Limits != upper {
			t.Fatal(got)
		}
		if auto {
			if got.Effective.Scan != 1 || got.BackgroundReads != 1 {
				t.Fatal(got)
			}
		} else if got.Effective != upper || got.BackgroundReads != 3 {
			t.Fatal(got)
		}
		canceled, stop := context.WithCancel(ctx)
		stop()
		if err := c.SetLimits(canceled, upper, !auto); !errors.Is(err, context.Canceled) || c.Concurrency() != got {
			t.Fatal("rejected change altered live settings", err, c.Concurrency())
		}
	}
}

func TestAdaptiveIOContinuousStall(t *testing.T) {
	c := &Covers{budget: newRenderBudget(16)}
	upper := defaults(16)
	c.budget.applyLimits(upper, true)
	now := time.Now()
	for range 4 {
		now = now.Add(7 * time.Second)
		c.budget.recordIO(now, 7*time.Second, 4096, true)
	}
	if c.BackgroundLimit() != 2 {
		t.Fatal("time spent reading counted as idle", c.Concurrency())
	}
	upper.Previews++
	c.budget.applyLimits(upper, true)
	if c.BackgroundLimit() != 2 {
		t.Fatal("editing previews cleared storage pressure")
	}
}

// Fill the real reader queue to capacity at each step. Speculative reads
// use the same grants as digests but report saturation without a timeout.
func TestAdaptiveIOReadQueue(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		c := &Covers{budget: newRenderBudget(16)}
		b := c.budget
		b.applyLimits(defaults(16), automatic)
		ctx := context.Background()
		slots := func() int {
			n := 0
			for {
				err := b.acquireRead(ctx, speculative)
				if errors.Is(err, errBusy) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				n++
				defer b.releaseRead()
			}
			return n
		}
		now := time.Now()
		feed := func(count int, elapsed time.Duration) {
			for range count {
				now = now.Add(100 * time.Millisecond)
				b.recordIO(now, elapsed, 64<<10, true)
			}
		}
		before := slots()
		held, err := c.AcquireBackgroundRead(ctx)
		if err != nil {
			t.Fatal(err)
		}
		feed(35, 90*time.Millisecond)
		during := slots() + 1
		held()
		feed(145, time.Millisecond)
		after := slots()
		t.Logf("automatic=%v, slots before/during/after: %d/%d/%d", automatic, before, during, after)
		if before != 4 || after != 4 || automatic && during != 1 || !automatic && during != 4 {
			t.Fatal("unexpected background read capacity")
		}
	}
}

func TestForegroundBackoffAndScanThrottle(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(16)
	if err := c.loadLimits(); err != nil {
		t.Fatal(err)
	}
	if c.ScanLimit() != 8 || c.Concurrency().BackgroundReads != 4 {
		t.Fatalf("unexpected defaults: %+v", c.Concurrency())
	}
	endFG := c.BeginForeground(0)
	if c.ScanLimit() != 1 || c.Concurrency().BackgroundReads != 1 {
		t.Fatalf("foreground did not throttle scan/background reads: scan=%d reads=%d", c.ScanLimit(), c.Concurrency().BackgroundReads)
	}
	endFG()
	if c.ScanLimit() != 8 || c.Concurrency().BackgroundReads != 4 {
		t.Fatalf("limits did not restore after foreground: scan=%d reads=%d", c.ScanLimit(), c.Concurrency().BackgroundReads)
	}

	// Sustained slow foreground responses while background work is active halve limits.
	now := time.Now()
	c.budget.recordForegroundSlow(now, 200*time.Millisecond, 150*time.Millisecond)
	if c.Concurrency().Effective.Scan != 8 || c.Concurrency().Effective.Background != 4 {
		t.Fatalf("single borderline slow foreground dropped concurrency: %+v", c.Concurrency().Effective)
	}
	c.budget.recordForegroundSlow(now.Add(300*time.Millisecond), 220*time.Millisecond, 150*time.Millisecond)
	if c.Concurrency().Effective.Scan != 4 || c.Concurrency().Effective.Background != 2 {
		t.Fatalf("sustained slow foreground did not halve limits: %+v", c.Concurrency().Effective)
	}
	// A severely slow foreground response after the 1s drop interval halves again.
	c.budget.recordForegroundSlow(now.Add(1500*time.Millisecond), 600*time.Millisecond, 150*time.Millisecond)
	if c.Concurrency().Effective.Scan != 2 || c.Concurrency().Effective.Background != 1 {
		t.Fatalf("severe slow foreground did not halve limits: %+v", c.Concurrency().Effective)
	}
}

func TestWarmBatchDefersDuringScanAndForeground(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(8)
	c.budget.warmCooldown = 30 * time.Millisecond
	c.budget.applyLimits(Limits{Scan: 4, Background: 4, Transcodes: 4, Previews: 4}, true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var seen atomic.Int32
	c.BindCoverSource(func(string, int, int) (string, string, int, int, []int, string) {
		seen.Add(1)
		return "", "", 0, 0, nil, ""
	})

	// 1. Active scan caps warmup to the initial head (16) until scan ends.
	endScan := c.BeginScan()
	c.WarmBatch(ctx, map[string]struct{}{"first": {}, "second": {}}, nil)
	ids := make(map[string]struct{}, 24)
	for i := range 24 {
		ids["b"+strconv.Itoa(i)] = struct{}{}
	}
	done := make(chan struct{})
	go func() {
		c.WarmBatch(ctx, ids, nil)
		close(done)
	}()
	deadline := time.Now().Add(time.Second)
	for seen.Load() < 16 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	if got := seen.Load(); got != 16 {
		t.Fatalf("during active scan warmed %d books, want 16", got)
	}
	endScan()
	<-done
	if got := seen.Load(); got != 26 {
		t.Fatalf("after scan ended warmed %d books, want 26", got)
	}
	endScan = c.BeginScan()
	c.WarmBatch(ctx, map[string]struct{}{"next": {}}, nil)
	endScan()
	if got := seen.Load(); got != 27 {
		t.Fatalf("next scan did not get a new quota: %d", got)
	}

	// 2. Active foreground pauses WarmBatch until foreground finishes.
	seen.Store(0)
	endFG := c.BeginForeground(0)
	small := map[string]struct{}{"x1": {}, "x2": {}}
	done2 := make(chan struct{})
	go func() {
		c.WarmBatch(ctx, small, nil)
		close(done2)
	}()
	time.Sleep(30 * time.Millisecond)
	if got := seen.Load(); got != 0 {
		t.Fatalf("warmed %d books while foreground was active", got)
	}
	endFG()
	<-done2
	if got := seen.Load(); got != 2 {
		t.Fatalf("warmed %d books after foreground finished, want 2", got)
	}
}

// Compare cached metadata calls with and without the live feedback path.
func BenchmarkScanObservation(b *testing.B) {
	root := b.TempDir()
	const count = 4096
	for i := range count {
		if err := os.WriteFile(filepath.Join(root, strconv.Itoa(i)+".cbz"), nil, 0600); err != nil {
			b.Fatal(err)
		}
	}
	c := &Covers{budget: newRenderBudget(16)}
	c.budget.applyLimits(defaults(16), true)
	w := scan.Walker{Limit: c.ScanLimit}
	for _, mode := range []string{"baseline", "automatic"} {
		if mode == "automatic" {
			w.ObserveIO = c.ObserveIO
		}
		b.Run(mode, func(b *testing.B) {
			for range b.N {
				if got, _, err := w.FilesInDirectory(root, ".", count); err != nil || len(got) != count {
					b.Fatal(len(got), err)
				}
			}
		})
	}
}

func TestWarmBatchReleasesCompletedBooksDuringForeground(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(8)
	c.budget.applyLimits(Limits{Scan: 4, Background: 2, Transcodes: 4, Previews: 4}, false)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	begun := make(chan struct{}, 3)
	gate := make(chan struct{})
	freed := make(chan struct{}, 3)
	done := make(chan struct{})
	c.BindCoverSource(func(string, int, int) (string, string, int, int, []int, string) {
		begun <- struct{}{}
		select {
		case <-gate:
		case <-ctx.Done():
		}
		return "", "", 0, 0, nil, ""
	})
	go func() {
		defer close(done)
		c.WarmBatch(ctx, map[string]struct{}{"a": {}, "b": {}, "c": {}}, func(context.Context, string) (func(), error) {
			return func() { freed <- struct{}{} }, nil
		})
	}()
	defer func() { cancel(); <-done }()
	for range 2 {
		select {
		case <-begun:
		case <-ctx.Done():
			t.Fatal("expected two in-flight covers")
		}
	}
	defer c.BeginForeground(0)()
	close(gate)
	for range 2 {
		select {
		case <-freed:
		case <-ctx.Done():
			t.Fatal("completed cover still owns book during foreground pause")
		}
	}
	cancel()
	<-done
	if len(begun) != 0 {
		t.Fatal("third cover started during foreground pause")
	}
}
