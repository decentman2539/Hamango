package reader

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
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
			c.budget.recordIO(now, latency, bytes)
		}
	}
	check(8, 4)
	// A sleeping disk may unblock a whole batch at once.
	feed(10, 0, time.Millisecond)
	for range 16 {
		c.budget.recordIO(now, 3*time.Second, 0)
	}
	feed(25, 0, time.Millisecond)
	feed(20, 512<<10, 25*time.Millisecond)
	check(8, 4)
	// Short cached reads should not hide sustained stalls.
	for range 15 {
		feed(1, 32<<10, 90*time.Millisecond)
		for range 100 {
			c.budget.recordIO(now, time.Microsecond, 4096)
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
			c.budget.recordIO(now, 120*time.Millisecond, 4096)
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
		c.budget.recordIO(now, 7*time.Second, 4096)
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
				b.recordIO(now, elapsed, 64<<10)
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
