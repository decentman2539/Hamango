package visual

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math/rand"
	"testing"

	"github.com/disintegration/imaging"
)

// Repeated panel borders and lettering are deliberate distractors.

func panels(seed int64) *image.Gray {
	im := image.NewGray(image.Rect(0, 0, 640, 920))
	draw.Draw(im, im.Bounds(), image.White, image.Point{}, draw.Src)
	r := rand.New(rand.NewSource(seed))
	for y := 10; y < 900; y += 300 {
		for x := 10; x < 630; x += 310 {
			draw.Draw(im, image.Rect(x, y, x+300, y+292), image.Black, image.Point{}, draw.Src)
			draw.Draw(im, image.Rect(x+5, y+5, x+295, y+287), image.White, image.Point{}, draw.Src)
			for i := 0; i < 58; i++ {
				a, b := x+10+r.Intn(235), y+10+r.Intn(215)
				draw.Draw(im, image.Rect(a, b, a+6+r.Intn(47), b+6+r.Intn(47)), image.NewUniform(color.Gray{uint8(r.Intn(200))}), image.Point{}, draw.Src)
			}
		}
	}
	return im
}

func preview(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, imaging.Resize(img, 320, 0, imaging.Box), &jpeg.Options{Quality: 78}); err != nil {
		t.Fatal(err)
	}
	data, _, err := new(Extractor).Extract(b.Bytes(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCropSearch(t *testing.T) {
	page := panels(11)
	part := page.SubImage(image.Rect(93, 372, 487, 718))
	degraded := imaging.AdjustContrast(imaging.Blur(imaging.Resize(part, 139, 0, imaging.Box), 0.7), -28)
	for _, img := range []image.Image{page, part, degraded} {
		q := NewQuery(img)
		if score := q.Score(preview(t, page)); score == 0 {
			t.Errorf("lost source for %v", img.Bounds())
		}
		for seed := int64(1); seed <= 6; seed++ {
			if score := q.Score(preview(t, panels(seed))); score != 0 {
				t.Errorf("unrelated page seed %d: %d", seed, score)
			}
		}
	}
}

func TestCropFromRenderedPixels(t *testing.T) {
	page := panels(11)
	q := NewQuery(page.SubImage(image.Rect(93, 372, 487, 718)))
	for _, img := range []draw.Image{image.NewNRGBA(image.Rect(0, 0, 400, 500)), image.NewRGBA(image.Rect(0, 0, 400, 500))} {
		rect := image.Rect(4, 7, 324, 467)
		draw.Draw(img, rect, imaging.Resize(page, 320, 0, imaging.Box), image.Point{}, draw.Src)
		crop := img.(interface {
			SubImage(image.Rectangle) image.Image
		}).SubImage(rect)
		data, plane, err := new(Extractor).Extract(nil, crop)
		if err != nil || q.Score(data) == 0 || !q.Candidate(Coarse(data)) || plane.Bounds() != rect {
			t.Fatalf("missed crop from %T", img)
		}
	}
}

func TestExtractorDoesNotReuseBorrowedPlane(t *testing.T) {
	var x Extractor
	g := image.NewGray(image.Rect(0, 0, 320, 480))
	g.Pix[0] = 245
	for _, img := range []image.Image{g, image.NewRGBA(g.Bounds()), g} {
		_, plane, err := x.Extract(nil, img)
		if err != nil || g.Pix[0] != 245 || plane.Bounds() != img.Bounds() {
			t.Fatal("input changed", err)
		}
	}
}

func TestSearchTallPagePanel(t *testing.T) {
	im := image.NewGray(image.Rect(0, 0, 168, 1800))
	for i := range 8 {
		draw.Draw(im, image.Rect(0, i*240, 168, i*240+240), imaging.Resize(panels(int64(i)), 168, 240, imaging.Box), image.Point{}, draw.Src)
	}
	q := NewQuery(im.SubImage(image.Rect(0, 1200, 168, 1488)))
	grid, _, err := new(Extractor).Extract(nil, im)
	if err != nil || !q.Candidate(Coarse(grid)) || q.Score(grid) == 0 {
		t.Fatal("missed a panel near the bottom of an uncropped long thumbnail")
	}
}

func TestRejectEmptyOrBroken(t *testing.T) {
	blank := image.NewGray(image.Rect(0, 0, 320, 450))
	data := preview(t, panels(9))
	if _, _, err := new(Extractor).Extract([]byte("not a preview"), nil); err == nil {
		t.Fatal("accepted invalid preview")
	}
	if NewQuery(blank).Score(data) != 0 || NewQuery(panels(9)).Score(preview(t, blank)) != 0 {
		t.Fatal("empty page matched")
	}
	for _, d := range [][]byte{nil, {1, 2, 3}, data[:len(data)/2]} {
		if NewQuery(panels(9)).Score(d) != 0 {
			t.Fatal("corrupt features matched")
		}
	}
}

func BenchmarkExtract(b *testing.B) {
	src := imaging.Resize(panels(12), 320, 0, imaging.Box)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, nil); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	var x Extractor
	for i := 0; i < b.N; i++ {
		if _, _, err := x.Extract(buf.Bytes(), nil); err != nil {
			b.Fatal(err)
		}
	}
}

func TestCandidateKeepsPanels(t *testing.T) {
	im := panels(31)
	d := preview(t, im)
	coarse := Coarse(d)
	if len(coarse) > len(d)*3/5 {
		t.Fatal("coarse representation is not sparse")
	}
	for _, box := range []image.Rectangle{im.Bounds(), image.Rect(305, 30, 602, 358), image.Rect(140, 475, 480, 816)} {
		q := NewQuery(im.SubImage(box))
		if !q.Candidate(coarse) || q.Score(d) == 0 {
			t.Fatalf("lost %v", box)
		}
		if q.Candidate(coarse[:len(coarse)-1]) {
			t.Fatal("truncated index")
		}
	}
}
