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

// Look for portrait panels independently on the oriented thumbnail.
// An illustrated flap may hide one fold, and a single panel can be off-centre.
// A full jacket needs a spine-side edge; a framed panorama alone is not enough.
func (layout coverLayout) frontPanel(img image.Image) image.Rectangle {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if layout == singlePage {
		return image.Rectangle{}
	}
	if h >= foldSamples {
		edges := verticalFolds(img)
		var left, right, single image.Rectangle
		var bestLeft, bestRight, bestSingle int
		for x, a := range edges {
			if a == 0 {
				continue
			}
			for y := x + h*60/100; y <= min(w-1, x+h*82/100); y++ {
				if edges[y] == 0 {
					continue
				}
				// Prefer sustained edges and use proximity to a typical portrait
				// aspect to break ties between borders within a panel.
				delta := (y-x)*100/h - 71
				score := a + edges[y] - max(delta, -delta)
				panel := image.Rect(x+1, 0, y-1, h).Add(b.Min)
				if y <= w/2 && (layout == spreadCover || y >= w/2-h/10) && score > bestLeft {
					left, bestLeft = panel, score
				} else if x >= w/2 && (layout == spreadCover || x <= w/2+h/10) && score > bestRight {
					right, bestRight = panel, score
				}
				if layout == spreadCover && score > bestSingle {
					single, bestSingle = panel, score
				}
			}
		}
		// An offset panel crossing the centre is valid on a spread unless
		// there is independent evidence for a pair of complete panels.
		if !single.Empty() && (left.Empty() || right.Empty()) {
			return single
		}
		if !left.Empty() {
			return left
		}
		if !right.Empty() {
			return right
		}
		// A borderless spread may only have a seam. Require both sides
		// to fit the same portrait proportions as a bounded panel.
		if layout == spreadCover {
			best := 0
			for x, strength := range edges {
				if strength == 0 || min(x, w-x)*100 < h*60 || max(x, w-x)*100 > h*82 {
					continue
				}
				if strength > edges[best] || strength == edges[best] && min(x, w-x) > min(best, w-best) {
					best = x
				}
			}
			if best > 0 {
				// The three-pixel difference gives a hard seam three equal
				// scores. Keep its centre instead of the pixel on the back.
				lo, hi := best, best
				for lo > 0 && edges[lo-1] == edges[best] {
					lo--
				}
				for hi+1 < w && edges[hi+1] == edges[best] {
					hi++
				}
				b.Max.X = b.Min.X + (lo+hi)/2
				return b
			}
		}
	}
	if layout == spreadCover {
		b.Max.X = b.Min.X + w/2
		return b
	}
	return image.Rectangle{}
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
			if max(diff(a.R, b.R), diff(a.G, b.G), diff(a.B, b.B)) >= 24 {
				counts[x]++
			}
		}
	}
	edges := make([]int, w)
	for x := 4; x < w-4; x++ {
		if counts[x] >= foldSamples*6/10 && counts[x]-(counts[x-4]+counts[x+4])/2 >= foldSamples/5 {
			edges[x] = counts[x]
		}
	}
	return edges
}
