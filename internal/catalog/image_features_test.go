package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"hamango/internal/visual"
)

func TestImageFeatureCompatibility(t *testing.T) {
	// Version tiles-2, including odd grids and non-contiguous rows.
	draft := imageFeatureFile{pages: 5}
	var extractor visual.Extractor
	defer draft.close()
	dir := t.TempDir()
	sum := sha256.New()
	for _, size := range []image.Point{{320, 480}, {168, 1800}, {44, 86}, {287, 433}, {320, 480}} {
		r := image.Rectangle{Min: image.Pt(3, 7), Max: size.Add(image.Pt(3, 7))}
		img := image.NewRGBA(r.Inset(-3)).SubImage(r).(*image.RGBA)
		for i := 0; i < len(img.Pix); i += 4 {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = byte(i/29), byte(i/93), byte(i%133), 255
		}
		data, gray, err := extractor.Extract(nil, img)
		if err != nil {
			t.Fatal(err)
		}
		print := fingerprintImage(gray)
		sum.Write(print[:])
		if err := draft.append(dir, data, false); err != nil {
			t.Fatal(err)
		}
	}
	sum.Write(draft.prefix)
	sum.Write(draft.dense)
	if got := hex.EncodeToString(sum.Sum(nil)); got != "a73fbec2a4f7eaf1f3a9fe69c7b372f11a50e287ea731c8917997b9a46bf69ab" {
		t.Fatal("index bytes changed", got)
	}
}

// A missed candidate must not cause a dense read. A hit near the end of
// a long volume still needs the correct offset across failed and blank pages.
func TestImageSearchTwoStage(t *testing.T) {
	dir := t.TempDir()
	file := imageCandidate{imageEntry: imageEntry{name: "search.pages", pages: 4096}}
	first, _, err := new(visual.Extractor).Extract(workImage(139, 20, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := new(visual.Extractor).Extract(workImage(53, 24, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	probe := visual.Coarse(second)
	if len(probe) == 0 || bytes.Equal(probe, visual.Coarse(first)) {
		t.Fatal("indistinct fixture")
	}
	f, err := os.Create(filepath.Join(dir, file.name))
	if err != nil {
		t.Fatal(err)
	}
	var draft imageFeatureFile
	defer draft.close()
	for n := 1; n <= file.pages; n++ {
		data := first
		switch n {
		case 1, 2:
			data = nil
		case file.pages:
			data = second
		}
		if err := draft.append(dir, data, n == 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := draft.write(f); err != nil {
		t.Fatal(err)
	}
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	r := newImageSearchReader()
	selected := 0
	err = r.match(context.Background(), dir, &file, func(p []byte) bool { return bytes.Equal(p, probe) }, func(p []byte) int {
		selected++
		if !bytes.Equal(p, second) {
			t.Fatal("wrong dense offset")
		}
		return 100
	})
	if err != nil || selected != 1 || file.position != file.pages || r.scanned != file.pages-2 || r.candidates != 1 {
		t.Fatal("unexpected two-stage result", file, selected, r.scanned, r.candidates, err)
	}
	if err := os.Truncate(filepath.Join(dir, file.name), size-1); err != nil {
		t.Fatal(err)
	}
	// Check the overall file length even when no candidates are selected.
	if err := r.match(context.Background(), dir, &file, func([]byte) bool { return false }, nil); err == nil {
		t.Fatal("accepted truncated dense tail")
	}
}

// Include file open and the actual prefix read in both measurements.
// The repeated grid deliberately produces many spatial distractors.
func BenchmarkImageSearchRefine(b *testing.B) {
	b.Run("grid", func(b *testing.B) {
		benchmarkImageSearchVolume(b, func(seed int) []byte { return workImage(seed, 20, false) })
	})
	b.Run("varied", func(b *testing.B) {
		benchmarkImageSearchVolume(b, func(seed int) []byte {
			im := image.NewGray(image.Rect(0, 0, 320, 450))
			rng := rand.New(rand.NewPCG(uint64(seed), 71))
			for range 140 {
				x, y := rng.IntN(300), rng.IntN(430)
				box := image.Rect(x, y, x+10+rng.IntN(46), y+10+rng.IntN(50))
				draw.Draw(im, box, image.NewUniform(color.Gray{Y: uint8(rng.Uint32())}), image.Point{}, draw.Src)
			}
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, im, nil); err != nil {
				b.Fatal(err)
			}
			return buf.Bytes()
		})
	})
}

func benchmarkImageSearchVolume(b *testing.B, page func(int) []byte) {
	dir := b.TempDir()
	file := imageCandidate{imageEntry: imageEntry{name: "bench.pages", pages: 1024}}
	f, err := os.Create(filepath.Join(dir, file.name))
	if err != nil {
		b.Fatal(err)
	}
	var draft imageFeatureFile
	defer draft.close()
	raw := page(139)
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		b.Fatal(err)
	}
	query := visual.NewQuery(img)
	var samples [32][]byte
	for i := range samples {
		samples[i], _, err = new(visual.Extractor).Extract(page(i*7+3), nil)
		if err != nil {
			b.Fatal(err)
		}
	}
	source, _, err := new(visual.Extractor).Extract(raw, nil)
	if err != nil {
		b.Fatal(err)
	}
	for n := 1; n <= file.pages; n++ {
		data := samples[n%len(samples)]
		if n == file.pages {
			data = source
		}
		if err := draft.append(dir, data, false); err != nil {
			b.Fatal(err)
		}
	}
	if err := draft.write(f); err != nil {
		b.Fatal(err)
	}
	f.Close()
	for _, run := range []struct {
		name  string
		admit func([]byte) bool
	}{
		{"all", func([]byte) bool { return true }},
		{"coarse", query.Candidate},
	} {
		b.Run(run.name, func(b *testing.B) {
			r := newImageSearchReader()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				file.score, file.position = 0, 0
				if err := r.match(context.Background(), dir, &file, run.admit, query.Score); err != nil || file.position != file.pages {
					b.Fatal("wrong source page", file, err)
				}
			}
			b.ReportMetric(float64(r.candidates)/float64(b.N), "refined/op")
		})
	}
}
