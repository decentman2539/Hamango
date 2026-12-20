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
		if height > 0 {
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

func TestStripCoverAndPreview(t *testing.T) {
	for _, tc := range []struct {
		name    string
		heights []int
		want    int
	}{
		{"square intro", []int{100, 150, 400, 400, 400}, 150},
		{"banner and two title pages", []int{53, 140, 140, 824, 964, 897}, 140},
		{"banner mistaken for spread", []int{70, 140, 140, 824, 964, 897}, 140},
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
				if err := c.Select("book", 3, len(tc.heights)); err != nil {
					t.Fatal(err)
				}
				data, err = c.Image(ctx, "book", path, "v", len(tc.heights))
				check(data, err, tc.heights[2])
			}
		})
	}
}
