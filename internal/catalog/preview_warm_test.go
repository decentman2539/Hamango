package catalog

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"syscall"
	"testing"
)

type warmPages struct {
	samplePages
	saved *int
}

func (w warmPages) WarmPage(ctx context.Context, n int) error {
	_, err := w.Page(ctx, n)
	return err
}
func (warmPages) RetainPreviews() {}
func (w warmPages) FlushPreviews(context.Context) (int, int64, error) {
	*w.saved++
	return 1, 12, nil
}

func TestPreviewWarm(t *testing.T) {
	_, lib, _, a, b := recommendationFixture(t)
	lib.ConfigureImageSearch(t.TempDir())
	if err := lib.QueuePreviewWarm(""); !errors.Is(err, ErrPreviewWarmUnavailable) {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := lib.EnableImageSearch(ctx); err != nil {
		t.Fatal(err)
	}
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
			return warmPages{func(_ context.Context, n int) ([]byte, error) {
				seen = append(seen, n)
				if n == 3 {
					if failure == context.Canceled {
						cancel()
					}
					return nil, failure
				}
				return nil, nil
			}, &flushed}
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
