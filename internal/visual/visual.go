// Package visual finds a cropped screenshot in a page preview. It stores
// only local contrast, without the original colors or a copy of the page.
package visual

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/draw"
	"image/jpeg"
	"math/bits"

	"github.com/disintegration/imaging"
)

// Version changes only when the on-disk feature layout or extraction changes.
const Version = "tiles-2"

// QuerySide bounds the longer edge after decoding the screenshot.
const QuerySide = 1024

const (
	cell   = 6
	tile   = 8 * cell
	step   = 24
	sample = 3
	stride = step / sample
)

// Extractor belongs to one sequential pass over a volume. Never write
// into a borrowed gray or YCbCr plane: only rgb is our own storage.
type Extractor struct {
	rgb, cells, dense []byte
	gray              image.Gray
}

// Extract uses fresh pixels when available, decoding cached JPEGs once.
// Both results are borrowed until the next call.
func (x *Extractor) Extract(preview []byte, img image.Image) ([]byte, image.Image, error) {
	if img == nil {
		var err error
		img, err = jpeg.Decode(bytes.NewReader(preview))
		if err != nil {
			return nil, nil, err
		}
	}
	plane, pitch := x.luminance(img)
	x.gray = image.Gray{Pix: plane, Stride: pitch, Rect: img.Bounds()}
	return x.grid(), &x.gray, nil
}

// Luminance returns a read-only plane starting at img.Bounds().Min and
// its row stride. Gray and YCbCr subimages already offset their slices.
func Luminance(img image.Image) ([]byte, int) {
	return new(Extractor).luminance(img)
}

func (x *Extractor) luminance(img image.Image) ([]byte, int) {
	switch im := img.(type) {
	case *image.RGBA:
		return x.rgbPlane(im.Pix, im.Stride, im.Bounds())
	case *image.NRGBA:
		if im.Opaque() {
			return x.rgbPlane(im.Pix, im.Stride, im.Bounds())
		}
	case *image.Gray:
		return im.Pix, im.Stride
	case *image.YCbCr:
		return im.Y, im.YStride
	}
	b := img.Bounds()
	g := image.NewGray(b)
	draw.Draw(g, b, img, b.Min, draw.Src)
	return g.Pix, g.Stride
}

func buffer(buf []byte, n int) []byte {
	if cap(buf) < n {
		return make([]byte, n)
	}
	return buf[:n]
}

// Same Y coefficients as color.RGBToYCbCr, without per-pixel interface calls.
func (x *Extractor) rgbPlane(src []byte, pitch int, rect image.Rectangle) ([]byte, int) {
	w, h := rect.Dx(), rect.Dy()
	x.rgb = buffer(x.rgb, w*h)
	dst := x.rgb
	luma := func(p []byte) byte {
		return byte((19595*uint32(p[0]) + 38470*uint32(p[1]) + 7471*uint32(p[2]) + 32768) >> 16)
	}
	for y := range h {
		row := src[y*pitch : y*pitch+w*4]
		out := dst[y*w : y*w+w]
		for len(out) >= 4 {
			p := row[:16]
			out[0], out[1], out[2], out[3] = luma(p), luma(p[4:]), luma(p[8:]), luma(p[12:])
			out, row = out[4:], row[16:]
		}
		for i := range out {
			out[i] = luma(row[i*4:])
		}
	}
	return dst, w
}

// grid encodes a regular grid of half-overlapping tiles. Position
// is implicit: the page only needs two dimensions and eight bytes per tile.
func (x *Extractor) grid() []byte {
	w, h := x.gray.Rect.Dx(), x.gray.Rect.Dy()
	// The encoded grid uses one byte per axis. A narrow, uncropped strip
	// can be taller than a query while still using fewer than 256 rows.
	if min(w, h) < tile || (max(w, h)-tile)/step >= 255 || w*h > QuerySide*QuerySide {
		return nil
	}
	// Average each block once, reusing it across adjacent tiles.
	plane, pitch := x.gray.Pix, x.gray.Stride
	width := w / cell
	x.cells = buffer(x.cells, width*(h/cell))
	values := x.cells
	for j := range h / cell {
		for i := range width {
			start := (j*pitch + i) * cell
			total := 0
			for range cell {
				row := plane[start : start+cell]
				// A tiles-2 cell has exactly six samples per row.
				total += int(row[0]) + int(row[1]) + int(row[2]) + int(row[3]) + int(row[4]) + int(row[5])
				start += pitch
			}
			values[j*width+i] = byte(total / (cell * cell))
		}
	}
	cols, rows := (w-tile)/step+1, (h-tile)/step+1
	x.dense = buffer(x.dense, 2+cols*rows*8)
	data := x.dense
	data[0], data[1] = byte(cols), byte(rows)
	for y := range rows {
		for x := range cols {
			i := 2 + (y*cols+x)*8
			start := (y*width + x) * (step / cell)
			binary.LittleEndian.PutUint64(data[i:], pattern(values[start:], width, 1))
		}
	}
	return data
}

type integral struct {
	sum   []uint32
	pitch int
}

func summed(img image.Image) integral {
	b := img.Bounds()
	pitch := b.Dx() + 1
	s := integral{make([]uint32, pitch*(b.Dy()+1)), pitch}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := uint32(0)
		i := (y-b.Min.Y+1)*pitch + 1
		for x := b.Min.X; x < b.Max.X; x++ {
			switch p := img.(type) {
			case *image.Gray:
				row += uint32(p.GrayAt(x, y).Y)
			case *image.YCbCr:
				row += uint32(p.Y[p.YOffset(x, y)])
			default:
				r, g, b, a := img.At(x, y).RGBA()
				row += ((r*299+g*587+b*114)/1000 + 65535 - a) >> 8
			}
			s.sum[i] = row + s.sum[i-pitch]
			i++
		}
	}
	return s
}

func (s integral) area(x, y, r, b int) int {
	i, j := y*s.pitch, b*s.pitch
	return int(s.sum[j+r] - s.sum[j+x] - s.sum[i+r] + s.sum[i+x])
}

// Reject flat backgrounds, straight panel borders and very sparse tiles.
func pattern(values []byte, pitch, spacing int) uint64 {
	var c [64]int
	var total, squares int
	for j := range 8 {
		for k := range 8 {
			v := int(values[(j*pitch+k)*spacing])
			c[j*8+k] = v
			total += v
			squares += v * v
		}
	}
	if 64*squares-total*total < 64*64*8*8 {
		return 0
	}
	var mask uint64
	for i, v := range c {
		if v*64 > total {
			mask |= 1 << i
		}
	}
	if ones := bits.OnesCount64(mask); ones < 9 || ones > 55 {
		return 0
	}
	if bits.OnesCount64((mask^mask>>1)&0x7f7f7f7f7f7f7f7f) < 6 || bits.OnesCount64((mask^mask>>8)&0x00ffffffffffffff) < 6 {
		return 0
	}
	return mask
}

// The screenshot is much smaller than the collection. Index dense samples
// of it once and share the immutable lookup table across search workers.
type Query struct {
	heads   []int32
	anchors []anchor
	layers  []layer
}
type anchor struct {
	mask        uint64
	next        int32
	x, y, level uint8
}
type layer struct {
	cols, rows int
	masks      []uint64
}

// Interleave distant cells so that a short lookup key samples the whole tile.
func key(m uint64) uint64 {
	return m&0x11111 | (m>>19)&0x22222 | (m>>38)&0x44444 | (m>>44)&0x88888
}

func NewQuery(img image.Image) *Query {
	q := &Query{}
	b := img.Bounds()
	if min(b.Dx(), b.Dy()) < 24 {
		return q
	}
	// Bound working memory independently of the upload dimensions.
	if max(b.Dx(), b.Dy()) > QuerySide {
		img = imaging.Fit(img, QuerySide, QuerySide, imaging.Box)
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	s := summed(img)
	q.heads = make([]int32, 1<<20)
	q.anchors = make([]anchor, 1, 64000)
	// A screenshot can be a whole page, a panel or part of a panel.
	for side := 480.; side >= 88; side /= 1.085 {
		scale := float64(max(w, h)) / side
		cols, rows := (int(float64(w)/scale+0.5)-tile)/sample+1, (int(float64(h)/scale+0.5)-tile)/sample+1
		if min(cols, rows) < 1 || max(cols, rows) < 9 || scale*cell < 1 {
			continue
		}
		level := len(q.layers)
		l := layer{cols, rows, make([]uint64, cols*rows)}
		// Adjacent tiles reuse nearly all their cell averages.
		edge := func(i int) int { return int(float64(i*sample)*scale + 0.5) }
		pitch := cols + 14
		values := make([]byte, pitch*(rows+14))
		for y := 0; y < rows+14; y++ {
			top, bottom := edge(y), min(h, edge(y+2))
			for x := 0; x < pitch; x++ {
				left, right := edge(x), min(w, edge(x+2))
				values[y*pitch+x] = byte(s.area(left, top, right, bottom) / max(1, (right-left)*(bottom-top)))
			}
		}
		for y := range rows {
			for x := range cols {
				m := pattern(values[y*pitch+x:], pitch, cell/sample)
				if m == 0 {
					continue
				}
				l.masks[y*cols+x] = m
				i := key(m)
				q.anchors = append(q.anchors, anchor{m, q.heads[i], uint8(x), uint8(y), uint8(level)})
				q.heads[i] = int32(len(q.anchors) - 1)
			}
		}
		q.layers = append(q.layers, l)
	}
	return q
}

// Empty avoids opening the index for a blank or very small query.
func (q *Query) Empty() bool { return len(q.anchors) <= 1 }

// Score proposes translations from close tile pairs at each scale. A
// single collision can never win: the surrounding tiles must line up too.
func (q *Query) Score(data []byte) int {
	return q.match(data, false)
}

// Candidate uses staggered rows to find a plausible alignment before
// opening the dense part of the index. This is deliberately more lenient.
func (q *Query) Candidate(data []byte) bool {
	return q.match(data, true) > 0
}

func (q *Query) match(data []byte, coarse bool) int {
	if len(data) < 2 || q.Empty() {
		return 0
	}
	cols, rows := int(data[0]), int(data[1])
	data = data[2:]
	if len(data) != cols*rows*8 {
		return 0
	}
	best := 0
	for i := 0; i < len(data); i += 8 {
		m := binary.LittleEndian.Uint64(data[i:])
		if m == 0 {
			continue
		}
		n := q.heads[key(m)]
		// Repeated textures can fill a bucket. Bound per-tile work even
		// for degenerate input and rely on the other tiles for evidence.
		for tries := 0; n != 0 && tries < 6; tries++ {
			a := q.anchors[n]
			n = a.next
			d := bits.OnesCount64(m ^ a.mask)
			if d > 6 {
				continue
			}
			pos := i / 8
			l := q.layers[a.level]
			if coarse {
				if l.plausible(data, cols, rows, pos%cols, pos/cols, int(a.x), int(a.y), d) {
					return 1
				}
			} else {
				best = max(best, l.verify(data, cols, rows, pos%cols, pos/cols, int(a.x), int(a.y)))
			}
		}
	}
	return best
}

func (l layer) verify(data []byte, cols, rows, x, y, u, v int) int {
	// Check the same translation on the page grid around this anchor.
	hits, score, seen := 0, 0, 0
	var spanX, spanY int
	left, right := max(-x, -u/stride, -4), min(cols-x-1, (l.cols-1-u)/stride, 4)
	top, bottom := max(-y, -v/stride, -4), min(rows-y-1, (l.rows-1-v)/stride, 4)
	for dy := top; dy <= bottom; dy++ {
		for dx := left; dx <= right; dx++ {
			a := l.masks[(v+dy*stride)*l.cols+u+dx*stride]
			b := binary.LittleEndian.Uint64(data[((y+dy)*cols+x+dx)*8:])
			if a == 0 && b == 0 {
				continue
			}
			seen++
			if a != 0 && b != 0 {
				if d := bits.OnesCount64(a ^ b); d <= 12 {
					hits++
					spanX |= dx
					spanY |= dy
					score += 16 - d
				}
			}
		}
	}
	// A single row or column can match a panel border. Small crops
	// need a stronger consensus than a large neighborhood does.
	if spanX == 0 || spanY == 0 || hits < 6 || hits*3 < seen {
		return 0
	}
	if hits < 12 && (hits*3 < seen*2 || score < hits*9) {
		return 0
	}
	return score
}

const skip = 2

// Coarse keeps the black squares of a checkerboard, so every 2x2
// neighborhood has two representatives even at an arbitrary crop offset.
func Coarse(data []byte) []byte {
	if len(data) < 2 {
		return nil
	}
	cols, rows := int(data[0]), int(data[1])
	if len(data) != 2+cols*rows*8 {
		return nil
	}
	width := (cols + skip - 1) / skip
	out := make([]byte, 2+width*rows*8)
	out[0], out[1] = byte(width), byte(rows)
	for y := range rows {
		for x := y % skip; x < cols; x += skip {
			src := 2 + (y*cols+x)*8
			dst := 2 + (y*width+x/skip)*8
			copy(out[dst:dst+8], data[src:src+8])
		}
	}
	return out
}

// Recover the horizontal offset on the full grid, including the odd-row
// shift. Two nearby witnesses suffice; near crop boundaries where fewer
// than seven tiles can contribute, allow one very close witness instead.
func (l layer) plausible(data []byte, cols, rows, x, y, u, v, distance int) bool {
	hits, total := 1, 1
	for j := max(0, y-2); j <= min(rows-1, y+2); j++ {
		row := v + (j-y)*stride
		if row < 0 || row >= l.rows {
			continue
		}
		for k := max(0, x-1); k <= min(cols-1, x+1); k++ {
			col := u + ((k-x)*skip+j%skip-y%skip)*stride
			if col < 0 || col >= l.cols || j == y && k == x {
				continue
			}
			a := l.masks[row*l.cols+col]
			b := binary.LittleEndian.Uint64(data[(j*cols+k)*8:])
			if a == 0 && b == 0 {
				continue
			}
			total++
			if d := bits.OnesCount64(a ^ b); a != 0 && b != 0 && d <= 14 {
				hits++
				distance += d
				if hits >= 3 {
					return true
				}
			}
		}
	}
	return hits == 2 && total <= 6 && distance <= 14
}
