package reader

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func stripBook(t *testing.T, heights ...int) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "strip.cbz")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for i, height := range heights {
		w, err := z.Create(strconv.Itoa(i+1) + ".png")
		if err != nil {
			t.Fatal(err)
		}
		if height < 0 {
			// Valid dimensions but no pixels. Trying this candidate must
			// not prevent a later portrait from supplying the cover.
			var buf bytes.Buffer
			if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 100, -height))); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(buf.Bytes()[:33]); err != nil {
				t.Fatal(err)
			}
		} else if height > 0 {
			if err := png.Encode(w, image.NewGray(image.Rect(0, 0, 100, height))); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestStripCoverAfterHiddenFirst(t *testing.T) {
	c := testCovers(t)
	ctx := context.Background()
	path := stripBook(t, 150, 90, 132, 400, 400, 400)
	c.BindCoverSource(func(id string, selected, limit int) (string, string, int, int, []int, string) {
		body := []int{2, 3, 4, 5, 6}
		return path, "masked", 6, max(selected, 2), body[:min(limit, len(body))], ""
	})
	check := func(want int) {
		t.Helper()
		data, err := c.BookCard(ctx, "book", path, "masked", 6)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Height != want {
			t.Fatalf("got height %d, want %d: %v", cfg.Height, want, err)
		}
		if first, err := c.FirstPreview(ctx, "book", path, "masked"); err != nil || len(first) != 0 {
			t.Fatal("a visible page was cached as the hidden first page", err)
		}
		if hit, err := c.WarmCover(ctx, "book", path, "masked", 6); !hit || err != nil {
			t.Fatal("cover not reused", err)
		}
		pending := map[string]struct{}{"book": {}}
		if err := c.skipReady(ctx, pending); err != nil || len(pending) != 0 {
			t.Fatal("startup warm-up skipped a cache hit", err)
		}
	}
	check(132)
	if err := c.Select("book", 2, 6); err != nil {
		t.Fatal(err)
	}
	check(90)
	if err := c.Select("book", 1, 6); err != nil {
		t.Fatal(err)
	}
	check(132)
}

func TestStripCoverUsesCachedPortrait(t *testing.T) {
	for _, tc := range []struct {
		name, variant       string
		third, cached, want int
	}{
		{"full preview", ThumbnailVariant, -132, 132, 132},
		{"strip preview ignored", StripVariant, -132, 132, 145},
		{"invalid portrait falls back to source", ThumbnailVariant, 132, 70, 132},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testCovers(t)
			ctx := context.Background()
			// Page 1 is hidden. Page 2 is a banner. Only the header of
			// page 3 needs to be readable when its full preview is cached.
			path := stripBook(t, 150, 90, tc.third, 145, 400, 400, 400)
			stamp := coverTestStamp(t, path)
			c.BindCoverSource(func(id string, selected, limit int) (string, string, int, int, []int, string) {
				body := []int{2, 3, 4, 5, 6, 7}
				return path, "masked", 7, max(2, selected), body[:min(limit, len(body))], stamp
			})
			key := PageValidator("book", path, 3, stamp, tc.variant)
			if _, _, err := c.Preview(ctx, stripBook(t, tc.cached), 1, key); err != nil {
				t.Fatal(err)
			}
			got, err := c.Image(ctx, "book", path, "masked", 7)
			if err != nil {
				t.Fatal(err)
			}
			if cfg, err := jpeg.DecodeConfig(bytes.NewReader(got)); err != nil || cfg.Height != tc.want {
				t.Fatalf("got height %d, want %d: %v", cfg.Height, tc.want, err)
			}
		})
	}
}

func TestStripCoverAndPreview(t *testing.T) {
	for _, tc := range []struct {
		name    string
		heights []int
		want    int
	}{
		{"square intro", []int{100, 150, 400, 400, 400}, 150},
		{"banner and two title pages", []int{53, 140, 140, 824, 964, 897}, 140},
		{"banner mistaken for spread", []int{70, 140, 140, 824, 964, 897}, 140},
		{"four title pages", []int{53, 140, 140, 140, 140, 1018, 1260, 991, 1077}, 140},
		{"two banners", []int{28, 28, 148, 472, 583, 583}, 148},
		{"bad candidate", []int{53, 0, 150, 440, 520, 620}, 150},
		{"broken pixels", []int{53, -140, 150, 440, 520, 620}, 150},
		{"extra titles", []int{53, 142, 143, 144, 145, 146, 147, 140, 140, 140, 140, 140, 140, 140, 800, 900, 950, 800}, 142},
		{"two foldouts", []int{100, 150, 140, 150, 145, 155, 400, 400}, 100},
		{"no opening portrait", []int{100, 400, 440, 520, 610, 700, 140, 140}, 100},
		{"very tall", []int{400, 140}, 140},
		{"portrait", []int{130, 150, 400, 400, 400}, 130},
		{"two long pages", []int{400, 450}, 400},
		{"ordinary book", []int{100, 150, 140, 140, 400}, 100},
		{"unreadable second", []int{400, 0, 400}, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testCovers(t)
			ctx := context.Background()
			path := stripBook(t, tc.heights...)
			check := func(data []byte, err error, height int) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
				cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
				if err != nil || cfg.Height != height || cfg.Width != 100 {
					t.Fatalf("got %dx%d, want 100x%d, err=%v", cfg.Width, cfg.Height, height, err)
				}
			}
			data, err := c.BookCard(ctx, "book", path, "v", len(tc.heights))
			check(data, err, tc.want)
			data, err = c.Image(ctx, "book", path, "v", len(tc.heights))
			check(data, err, tc.want)
			data, err = c.FirstPreview(ctx, "book", path, "v")
			check(data, err, tc.heights[0])
			if len(tc.heights) > 2 {
				pages := make([]int, len(tc.heights))
				for i := range pages {
					pages[i] = i + 1
				}
				if tc.want != tc.heights[0] && !InspectStrip(ctx, path, len(pages), pages) {
					t.Fatal("cover and reader disagree on strip classification")
				}
				if err := c.SelectPage("book", 1, len(pages)); err != nil {
					t.Fatal(err)
				}
				data, err = c.Image(ctx, "book", path, "v", len(pages))
				check(data, err, tc.heights[0])
				if err := c.Select("book", 1, len(pages)); err != nil {
					t.Fatal(err)
				}
				data, err = c.Image(ctx, "book", path, "v", len(pages))
				check(data, err, tc.want)
				if err := c.Select("book", 3, len(tc.heights)); err != nil {
					t.Fatal(err)
				}
				data, err = c.Image(ctx, "book", path, "v", len(tc.heights))
				check(data, err, tc.heights[2])
			}
		})
	}
}
