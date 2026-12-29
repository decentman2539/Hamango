package reader

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestBackgroundReadSharedWithImages(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(4)
	c.budget.applyLimits(defaults(4), false)
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	path := stripBook(t, 100, 140, 420, 520)
	stamp := coverTestStamp(t, path)
	c.BindCoverSource(func(_ string, page, sample int) (string, string, int, int, []int, string) {
		return path, "v", 4, page, []int{1, 2, 3, 4}[:min(sample, 4)], stamp
	})
	w := c.IndexPreviews("book", path, "v", stamp)
	defer w.Close()
	w.RetainPreviews()
	if err := w.WarmPage(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.FlushPreviews(ctx); err != nil {
		t.Fatal(err)
	}

	// Simulate a catalog digest occupying the only background read slot.
	release, err := c.AcquireBackgroundRead(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.WarmPage(ctx, 3); err != nil {
		t.Fatal("an index hit waited for the archive", err)
	}
	if data, _, err := c.Preview(ctx, path, 1, "online"); err != nil || len(data) == 0 {
		t.Fatal("online preview waited for a background slot", err)
	}
	if err := c.WarmPreview(ctx, path, 4, "nearby"); !errors.Is(err, errBusy) {
		t.Error("speculative request did not yield", err)
	}
	for _, tc := range []struct {
		name string
		run  func(context.Context) error
	}{
		{"independent cover", func(ctx context.Context) error {
			_, err := c.WarmCover(ctx, "book", path, "v", 4)
			return err
		}},
		{"open index window", func(ctx context.Context) error {
			_, err := w.Page(ctx, 2)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wait, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
			defer cancel()
			if err := tc.run(wait); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("background image bypassed occupied read slot", err)
			}
		})
	}
	release()
	if err := w.WarmPage(ctx, 2); err != nil {
		t.Fatal("canceled reads blocked the next image", err)
	}
}

func TestBackgroundReadStream(t *testing.T) {
	c := &Covers{budget: newRenderBudget(1)}
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	stream, err := c.budget.openPageStream(ctx, func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("ab")), nil
	}, backfill)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var buf [1]byte
	if _, err := stream.Read(buf[:]); err != nil || buf[0] != 'a' {
		t.Fatal("first byte", err)
	}
	release, err := c.AcquireBackgroundRead(ctx)
	if err != nil {
		t.Fatal("decoder retained the read slot between reads", err)
	}
	defer release()
	stop()
	if _, err := stream.Read(buf[:]); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled stream read the next byte", err)
	}
}

func TestBackgroundReadDoesNotBlockOnlineCover(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(1)
	path := stripBook(t, 140)
	c.BindCoverSource(func(_ string, page, _ int) (string, string, int, int, []int, string) {
		return path, "v", 1, page, nil, ""
	})
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	release, err := c.AcquireBackgroundRead(ctx)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.WarmCover(ctx, "book", path, "v", 1)
		done <- err
	}()
	for ctx.Err() == nil {
		c.budget.mu.Lock()
		waiting := c.budget.backgroundReads.previews.Len() > 0
		c.budget.mu.Unlock()
		if waiting {
			break
		}
		time.Sleep(time.Millisecond)
	}
	// Same key, only one CPU. A cover queued behind the digest must not
	// own either the shared job or the last decoder.
	online, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	data, err := c.Image(online, "book", path, "v", 1)
	release()
	if warmErr := <-done; warmErr != nil {
		t.Error("warm", warmErr)
	}
	if err != nil || len(data) == 0 {
		t.Fatal("interactive cover waited behind digest", err)
	}
}

func TestBackgroundReadForeground(t *testing.T) {
	c := &Covers{budget: newRenderBudget(8)}
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	enter := func() func() {
		t.Helper()
		done, err := c.AcquireBackgroundRead(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	first, second := enter(), enter()
	end := c.BeginForegroundRead()
	// Foreground requests neither block behind occupied slots nor interrupt
	// an existing source read. When it finishes the next one must yield.
	second()
	wantBlocked := func() {
		t.Helper()
		short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		defer cancel()
		if done, err := c.AcquireBackgroundRead(short); err == nil {
			done()
			t.Error("started a second source read during foreground activity")
		} else if !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
	}
	wantBlocked()
	_, err := c.budget.run(ctx, "online", readingPage, func() ([]byte, error) {
		end()
		wantBlocked()
		first()
		first = enter() // the oldest pending read can still progress
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	second = enter()
	second()
	first()
}

func TestBackgroundReadStripProbe(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(1)
	path := stripBook(t, 100, 140, 420, 520, 620)
	k := coverKey{id: "book", version: coverVersion(path, "v"), page: 1}
	// Make the replacement available without an archive read, so only the
	// dimension probe could wait on the occupied budget.
	stamp := coverTestStamp(t, path)
	c.BindCoverSource(func(_ string, page, _ int) (string, string, int, int, []int, string) {
		return path, "v", 5, page, []int{1, 2, 3, 4, 5}, stamp
	})
	ctx := context.Background()
	if _, _, err := c.Preview(ctx, path, 2, PageValidator(k.id, path, 2, stamp, ThumbnailVariant)); err != nil {
		t.Fatal(err)
	}
	release, err := c.AcquireBackgroundRead(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if data := c.stripCover(short, k, path, 5, backfill, nil, previewHooks{}); data != nil || short.Err() == nil {
		t.Fatal("strip probe bypassed occupied background read slot")
	}
	if data := c.stripCover(ctx, k, path, 5, foreground, nil, previewHooks{}); len(data) == 0 {
		t.Fatal("missing online strip cover")
	}
}

func TestBackgroundReadLimitsAndCancellation(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(4)
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	set := func(n int) {
		t.Helper()
		l := defaults(4)
		l.Background = n
		if err := c.SetLimits(ctx, l, false); err != nil {
			t.Fatal(err)
		}
	}
	type result struct {
		done func()
		err  error
	}
	queued := func(wait context.Context) <-chan result {
		t.Helper()
		ready := make(chan result, 1)
		go func() {
			release, err := c.AcquireBackgroundRead(wait)
			ready <- result{release, err}
		}()
		for {
			c.budget.mu.Lock()
			n := c.budget.backgroundReads.previews.Len()
			c.budget.mu.Unlock()
			if n > 0 {
				return ready
			}
			select {
			case got := <-ready:
				t.Fatal("expected read to queue", got.err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			default:
				time.Sleep(time.Millisecond)
			}
		}
	}
	set(1)
	first, err := c.AcquireBackgroundRead(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ready := queued(ctx)
	set(2)
	second := <-ready
	if second.err != nil {
		t.Fatal("raising the limit did not wake a waiter", second.err)
	}
	set(1)
	first()
	ready = queued(ctx)
	second.done()
	next := <-ready
	if next.err != nil {
		t.Fatal("did not recover after lowering the limit", next.err)
	}

	// Cancellation may race with handoff. The next caller must be able
	// to use the only slot whether the waiter got a grant or gave it back.
	for range 16 {
		wait, cancel := context.WithCancel(ctx)
		ready := queued(wait)
		next.done()
		cancel()
		got := <-ready
		if got.err == nil {
			got.done()
		} else if !errors.Is(got.err, context.Canceled) || got.done != nil {
			t.Fatal("invalid cancellation result", got.err)
		}
		next.done, err = c.AcquireBackgroundRead(ctx)
		if err != nil {
			t.Fatal("cancellation leaked a slot", err)
		}
	}
	next.done()
}
