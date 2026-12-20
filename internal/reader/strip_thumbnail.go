package reader

import (
	"image"
	"image/draw"
	"math"

	"github.com/disintegration/imaging"
)

// Bound both the decoded working image and the time spent choosing crops.
// The native scanline decoders support reductions up to 1800 pixels per side.
const stripMaxHeight = 1800

func stripThumbnail(src image.Image) image.Image {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if h < 3*w || w < 4 {
		return src
	}
	bands := 2
	if h >= 15*w {
		bands = 4
	} else if h >= 8*w {
		bands = 3
	}
	// A single card keeps its aspect ratio across two, three or four crops.
	const gap = 3
	height := 9 * w / (4 * bands)
	img := imaging.Clone(src)
	detail, edges := stripRows(img)
	out := image.NewNRGBA(image.Rect(0, 0, w, bands*height+(bands-1)*gap))
	draw.Draw(out, out.Bounds(), image.Black, image.Point{}, draw.Src)
	weights := make([]float64, height)
	for i := range weights {
		d := (2*float64(i)+1)/float64(height) - 1
		weights[i] = 1 - .58*d*d
	}
	// Search each band independently so even a very dense panel can't
	// displace the beginning or end. Prefer quiet cuts and distinct views.
	last := -3 * w
	for j := range bands {
		start, end := j*h/bands, (j+1)*h/bands
		best, top := math.Inf(-1), start
		for y := start; y+height <= end; y++ {
			score := 0.0
			for i, weight := range weights {
				score += weight * detail[y+i]
			}
			score -= 1.2 * (edges[y] + edges[y+height-1])
			centerOffset := float64(2*y+height-start-end) / float64(end-start)
			score *= 1 - .09*math.Abs(centerOffset)
			score *= min(1, .47+.26*float64(y-last)/float64(w))
			if score > best {
				best, top = score, y
			}
		}
		dst := j * (height + gap)
		draw.Draw(out, image.Rect(0, dst, w, dst+height), img, image.Pt(0, top), draw.Src)
		last = top
	}
	return out
}

// Count local contrast, with smaller contributions from midtones and
// colour. White margins and solid black separators contribute almost zero.
func stripRows(img *image.NRGBA) ([]float64, []float64) {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	detail, edges := make([]float64, h), make([]float64, h)
	above := make([]float64, w)
	for y := range h {
		left := 0.0
		for x := range w {
			p := img.Pix[y*img.Stride+4*x:]
			r, g, b := float64(p[0]), float64(p[1]), float64(p[2])
			luma := (3*r + 6*g + b) / 10
			if x > 0 && x < w-1 && y > 0 {
				edge := math.Abs(luma-left) + math.Abs(luma-above[x])
				edges[y] += min(edge, 55) / 55
				d := (luma - 128) / 128
				chroma := max(r, g, b) - min(r, g, b)
				value := 2.2*min(edge, 42)/42 + .32*(1-d*d*d*d) + .18*min(chroma/40, 1)
				detail[y] += value * (1 - .35*math.Abs(2*float64(x)/float64(w)-1))
			}
			left, above[x] = luma, luma
		}
	}
	return detail, edges
}
