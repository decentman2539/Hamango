package reader

import (
	"image"
	"image/draw"
)

type coverLayout uint8

const (
	singlePage coverLayout = iota
	spreadCover
	jacketCover
)

// Work on the oriented thumbnail, never the original scan. A jacket has
// two similar portrait panels, a narrow central spine and two outer flaps.
// A plain panorama should not be cut just because it has the same aspect.
func (layout coverLayout) frontPanel(img image.Image) image.Rectangle {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if layout == spreadCover {
		b.Max.X = b.Min.X + w/2
		return b
	}
	if layout != jacketCover || h < foldSamples {
		return image.Rectangle{}
	}
	edges := verticalFolds(img)
	// Look for each pair together. The mirrored edge helps distinguish a
	// fold from an illustrated border or a block of advertising on a flap.
	pair := func(lo, hi int) (left, right int) {
		best := 0
		for x := lo; x <= hi; x++ {
			if edges[x] == 0 {
				continue
			}
			for y := max(w-hi, w-x-h/40); y <= min(w-lo, w-x+h/40); y++ {
				if edges[y] == 0 {
					continue
				}
				if score := edges[x] + edges[y]; score > best {
					left, right, best = x, y, score
				}
			}
		}
		return
	}
	spine, back := pair(w/2-h*7/100, w/2-max(2, h/100))
	if spine == 0 {
		return image.Rectangle{}
	}
	fold, opposite := pair(max(h/12, spine-h*82/100), spine-h*60/100)
	if fold == 0 || opposite-back < h*60/100 || opposite-back > h*82/100 {
		return image.Rectangle{}
	}
	// The three-pixel difference can put either edge one pixel outside
	// the panel. Leave that strip out to avoid a hairline from the flap.
	return image.Rect(fold+1, 0, spine-1, h).Add(b.Min)
}

const foldSamples = 96

// Count sustained colour changes across a three-pixel gap, allowing for
// antialiasing and slightly skewed scans. Reject busy texture where nearby
// columns score just as highly. Only one scanline of pixels is needed.
func verticalFolds(img image.Image) []int {
	b := img.Bounds()
	w := b.Dx()
	row := image.NewRGBA(image.Rect(0, 0, w, 1))
	counts := make([]int, w)
	for i := range foldSamples {
		draw.Draw(row, row.Bounds(), img, b.Min.Add(image.Pt(0, (2*i+1)*b.Dy()/(2*foldSamples))), draw.Src)
		for x := 2; x < w-1; x++ {
			a, b := row.RGBAAt(x-2, 0), row.RGBAAt(x+1, 0)
			diff := func(a, b byte) byte { return max(a, b) - min(a, b) }
			if max(diff(a.R, b.R), diff(a.G, b.G), diff(a.B, b.B)) >= 36 {
				counts[x]++
			}
		}
	}
	edges := make([]int, w)
	for x := 4; x < w-4; x++ {
		if counts[x] >= foldSamples*7/10 && counts[x]-(counts[x-4]+counts[x+4])/2 >= foldSamples/5 {
			edges[x] = counts[x]
		}
	}
	return edges
}
