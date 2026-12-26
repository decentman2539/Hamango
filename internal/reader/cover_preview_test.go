package reader

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"os"
	"testing"
	"time"

	"hamango/internal/archive"
)

func coverTestStamp(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	stamp := archive.FileVersion(info)
	if stamp == "" {
		t.Skip("no reliable file stamp on this platform")
	}
	return stamp
}

func TestCoverUsesCachedPage(t *testing.T) {
	for _, tc := range []struct {
		name               string
		selected, physical int
	}{
		{"automatic portrait", 0, 1},
		{"hidden opening", 0, 2},
		{"pinned first spread", 1, 1},
		{"pinned inner spread", 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testCovers(t)
			c.budget.applyLimits(Limits{Background: 1})
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			// The archive has headers but no decodable pixels. Only the
			// validated, physical page in the preview cache is available.
			path := stripBook(t, -150, -150)
			stamp := coverTestStamp(t, path)
			c.BindCoverSource(func(id string, selected, limit int) (string, string, int, int, []int, string) {
				return path, "v", 2, max(selected, tc.physical), nil, stamp
			})
			height := 150
			if tc.selected != 0 {
				if err := c.SelectPage("book", tc.selected, 2); err != nil {
					t.Fatal(err)
				}
				height = 70
			}
			source := stripBook(t, height, height)
			key := PageValidator("book", path, tc.physical, stamp, ThumbnailVariant)
			want, _, err := c.Preview(ctx, source, tc.physical, key)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.WarmCover(ctx, "book", path, "v", 2); err != nil {
				t.Fatal("cache hit reopened the archive", err)
			}
			if got, err := c.Image(ctx, "book", path, "v", 2); err != nil || !bytes.Equal(got, want) {
				t.Fatal("cached JPEG changed", err)
			}
			first, err := c.FirstPreview(ctx, "book", path, "v")
			if tc.selected != 0 || tc.physical != 1 {
				want = nil
			}
			if err != nil || !bytes.Equal(first, want) {
				t.Fatal("wrong first page", err)
			}
		})
	}
}

func TestCoverRejectsStalePage(t *testing.T) {
	c := testCovers(t)
	ctx := context.Background()
	path := stripBook(t, -150)
	stamp := coverTestStamp(t, path)
	key := PageValidator("book", path, 1, stamp, ThumbnailVariant)
	if _, _, err := c.Preview(ctx, stripBook(t, 150), 1, key); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ src, version, stamp string }{
		{path + ".moved.cbz", "v", stamp},
		{path, "v:body:changed", stamp},
		{path, "v", "changed"},
		{path, "v", ""},
	} {
		c.BindCoverSource(func(string, int, int) (string, string, int, int, []int, string) {
			return tc.src, tc.version, 1, 1, nil, tc.stamp
		})
		if _, err := c.Image(ctx, "book", path, "v", 1); err == nil {
			t.Fatalf("reused preview from another snapshot: %+v", tc)
		}
	}
}

func TestCoverRejectsPreviewAfterFileReplacement(t *testing.T) {
	c := testCovers(t)
	ctx := context.Background()
	path := stripBook(t, 150)
	stamp := coverTestStamp(t, path)
	c.BindCoverSource(func(string, int, int) (string, string, int, int, []int, string) {
		return path, "v", 1, 1, nil, stamp
	})
	key := PageValidator("book", path, 1, stamp, ThumbnailVariant)
	if _, _, err := c.Preview(ctx, path, 1, key); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(stripBook(t, 190), path); err != nil {
		t.Fatal(err)
	}
	got, err := c.Image(ctx, "book", path, "v", 1)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(got)); err != nil || cfg.Height != 190 {
		t.Fatal("used the old page before the next scan", cfg, err)
	}
}

func TestCoverCachedSpreadPreservesResolution(t *testing.T) {
	c := testCovers(t)
	ctx := context.Background()
	path, _ := coverBook(t, image.NewGray(image.Rect(0, 0, 1280, 960)))
	stamp := coverTestStamp(t, path)
	c.BindCoverSource(func(id string, selected, limit int) (string, string, int, int, []int, string) {
		return path, "v", 2, 1, []int{1, 2}, stamp
	})
	key := PageValidator("book", path, 1, stamp, ThumbnailVariant)
	full, _, err := c.Preview(ctx, path, 1, key)
	if err != nil {
		t.Fatal(err)
	}
	cover, err := c.Image(ctx, "book", path, "v", 2)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(cover))
	if err != nil || cfg.Width != 320 || cfg.Height != 480 {
		t.Fatal("automatic cover must use the original front panel", cfg, err)
	}
	// Simulate an old, cropped cover whose first preview is missing.
	if _, err := c.cache.Exec("UPDATE cover_state SET first_preview=NULL,card=0; DELETE FROM cover_images WHERE kind=2"); err != nil {
		t.Fatal(err)
	}
	// A cache hit needs no decoder even if all render slots are busy.
	c.budget = newRenderBudget(0)
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if _, err := c.WarmCover(ctx, "book", path, "v", 2); err != nil {
		t.Fatal("first preview recovery reopened the archive", err)
	}
	if got, err := c.FirstPreview(ctx, "book", path, "v"); err != nil || !bytes.Equal(got, full) {
		t.Fatal("cropped cover substituted for complete spread", err)
	}
}
