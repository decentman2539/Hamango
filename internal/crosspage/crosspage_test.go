package crosspage

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestRenderKeepsOriginalPageCoordinates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.cbz")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(file)
	for i, c := range []color.RGBA{{255, 0, 0, 255}, {0, 0, 255, 255}} {
		entry, err := z.Create(string(rune('1'+i)) + ".png")
		if err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, 100, 100))
		draw.Draw(img, img.Bounds(), &image.Uniform{C: c}, image.Point{}, draw.Src)
		if err := png.Encode(entry, img); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	data, err := Render(context.Background(), path, Candidate{FirstPage: 1, SecondPage: 2, Direction: "rtl", LeftCrop: 2, RightCrop: 3, Gap: 4})
	if err != nil {
		t.Fatal(err)
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if config.Width != 199 || config.Height != 100 {
		t.Fatalf("stitched dimensions = %dx%d, want 199x100", config.Width, config.Height)
	}
}

func TestCompareRejectsBlankSeam(t *testing.T) {
	pixels := make([]float64, 80*80)
	for i := range pixels {
		pixels[i] = 1
	}
	if _, ok := compare(sample{pixels: pixels, width: 80, height: 80, scaleX: 1, scaleY: 1}, sample{pixels: pixels, width: 80, height: 80, scaleX: 1, scaleY: 1}, 1, 2); ok {
		t.Fatal("blank facing pages must not become a cross-page candidate")
	}
}

func TestCompareFindsMissingMiddleGaps(t *testing.T) {
	const width, height = 80, 80
	for _, gap := range []int{1, 8, 24} {
		leftPixels := make([]float64, width*height)
		rightPixels := make([]float64, width*height)
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				leftPixels[y*width+x] = 0.5
				rightPixels[y*width+x] = 0.5
			}
		// The edge pattern repeats only after the missing strip. This makes
		// gap=0 look unrelated while the selected gap preserves the seam.
			for i := 0; i < 8; i++ {
				value := float64((y+i*3)%17) / 17
				leftPixels[y*width+width-1-i] = value
				rightPixels[y*width+gap+i] = value
			}
		}
		candidate, ok := compare(sample{pixels: leftPixels, width: width, height: height, scaleX: 1, scaleY: 1}, sample{pixels: rightPixels, width: width, height: height, scaleX: 1, scaleY: 1}, 1, 2)
		if !ok {
			t.Fatal("split pages with a missing seam must produce a candidate")
		}
		if candidate.Gap != gap {
			t.Fatalf("estimated gap = %d, want %d (%+v)", candidate.Gap, gap, candidate)
		}
	}
}
