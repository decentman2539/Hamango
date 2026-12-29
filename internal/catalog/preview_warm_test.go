package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"syscall"
	"testing"
)

type warmPages struct {
	samplePages
	saved    *int
	paused   bool
	flushErr error
}

func (w warmPages) PreviewPaused() bool { return w.paused }

func (w warmPages) WarmPage(ctx context.Context, n int) error {
	_, err := w.Page(ctx, n)
	return err
}
func (warmPages) RetainPreviews() {}
func (w warmPages) FlushPreviews(context.Context) (int, int64, error) {
	*w.saved++
	return 1, 12, w.flushErr
}

func TestPreviewWarm(t *testing.T) {
	_, lib, _, a, b := recommendationFixture(t)
	lib.ConfigureImageSearch(t.TempDir(), nil)
	if err := lib.QueuePreviewWarm(""); !errors.Is(err, ErrPreviewWarmUnavailable) {
		t.Fatal(err)
	}
	ctx := context.Background()
	setImageLibrary(t, lib, lib.primaryID, true)
	<-lib.imageSearch.wake
	if err := lib.QueuePreviewWarm("unknown"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	book := &lib.books[lib.byID[a]]
	book.Pages = 4
	book.ads, _ = newMask([]int{2}, 4)
	lib.books[lib.byID[b]].LibraryID = "another"
	for _, failure := range []error{nil, errors.New("bad page"), syscall.ENOSPC, context.Canceled} {
		if err := lib.QueuePreviewWarm(lib.primaryID); err != nil {
			t.Fatal(err)
		}
		if err := lib.QueuePreviewWarm(""); !errors.Is(err, ErrPreviewWarmUnavailable) {
			t.Fatal(err)
		}
		var seen []int
		var flushed int
		job := <-lib.imageSearch.warm
		if !slices.Equal(job, []string{a}) || !lib.PreviewWarmStatus().Running {
			t.Fatal(job)
		}
		pass, cancel := context.WithCancel(ctx)
		lib.warmPreviews(pass, job, func(b Book, stamp string) WorkPreviews {
			if b.ID != a || stamp == "" {
				t.Error("invalid warm source")
			}
			return warmPages{samplePages: func(_ context.Context, n int) ([]byte, error) {
				seen = append(seen, n)
				if n == 3 {
					if failure == context.Canceled {
						cancel()
					}
					return nil, failure
				}
				return nil, nil
			}, saved: &flushed}
		})
		cancel()
		s := lib.PreviewWarmStatus()
		want := []int{1, 3, 4}
		if failure == syscall.ENOSPC || failure == context.Canceled {
			want = want[:2]
		}
		if !s.Enabled || s.Running || s.LowSpace != (failure == syscall.ENOSPC) || s.Total != 1 || !slices.Equal(seen, want) || flushed != 1 {
			t.Fatal(s, seen, flushed)
		}
		if failure != context.Canceled && (s.Checked != 1 || (s.Failed != 0) != (failure != nil)) {
			t.Fatal(s)
		}
		if len(lib.imageSearch.entries) != 0 {
			t.Fatal("rebuilt search during preview-only pass")
		}
	}
}

func TestPreviewWarmStopsAtCapacity(t *testing.T) {
	_, lib, _, _, _ := recommendationFixture(t)
	lib.BackgroundLimit = func() int { return 1 }
	lib.ConfigureImageSearch(t.TempDir(), nil)
	setImageLibrary(t, lib, lib.primaryID, true)
	<-lib.imageSearch.wake
	for i := range lib.books {
		lib.books[i].Pages = 3
	}
	full := fmt.Errorf("preview limit: %w", syscall.ENOSPC)
	for _, stage := range []string{"paused", "page", "flush"} {
		t.Run(stage, func(t *testing.T) {
			if err := lib.QueuePreviewWarm(""); err != nil {
				t.Fatal(err)
			}
			var books, reads, flushed int
			lib.warmPreviews(context.Background(), <-lib.imageSearch.warm, func(b Book, stamp string) WorkPreviews {
				books++
				w := warmPages{saved: &flushed, paused: stage == "paused"}
				if stage == "flush" {
					w.flushErr = full
				}
				w.samplePages = func(_ context.Context, n int) ([]byte, error) {
					reads++
					if stage == "page" && n == 2 {
						return nil, full
					}
					return nil, nil
				}
				return w
			})
			s := lib.PreviewWarmStatus()
			wantReads := map[string]int{"paused": 0, "page": 2, "flush": 3}[stage]
			if !s.LowSpace || s.Running || s.Total != 2 || s.Checked != 1 || s.Failed != 1 || books != 1 || reads != wantReads {
				t.Fatal("continued after hitting preview limit", s, books, reads, flushed)
			}
		})
	}
}
