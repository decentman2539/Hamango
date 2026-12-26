package reader

import (
	"bytes"
	"context"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"math"
	"time"

	"hamango/internal/archive"
)

// Bound both the decoded working image and the time spent choosing crops.
// The native scanline decoders support reductions up to 1800 pixels per side.
const (
	stripMaxWidth  = 168
	stripMaxHeight = 1800
)

// Check on-disk JPEGs before feature extraction or preview conversion.
func indexPreviewConfig(ctx context.Context, data []byte) (image.Config, error) {
	if err := ctx.Err(); err != nil {
		return image.Config{}, err
	}
	started := time.Now()
	cfg, err := jpeg.DecodeConfig(pageInput{ctx, bytes.NewReader(data)})
	w, h := cfg.Width, cfg.Height
	if err == nil {
		switch {
		case !bytes.HasSuffix(data, []byte{0xff, 0xd9}):
			err = archive.ErrIncompleteImage
		case w < 1 || h < 1 || w > 320 || h > stripMaxHeight || (h > 480 && (w > stripMaxWidth || h < 3*w)):
			err = archive.ErrFullFrameLimit
		}
	}
	if err != nil {
		codecResult(ctx, started, err, "jpeg", "index_header", cfg, uint64(len(data)), 0, 0, 0)
		return image.Config{}, err
	}
	return cfg, ctx.Err()
}

// The caller holds the image slot. Reserve decode memory only if the
// retained JPEG cannot be served directly.
func (b *renderBudget) fromIndexPreview(ctx context.Context, data []byte, strip bool, priority renderPriority) ([]byte, error) {
	cfg, err := indexPreviewConfig(ctx, data)
	if err != nil {
		return nil, err
	}
	w, h := cfg.Width, cfg.Height
	if (!strip && h <= 480) || (strip && (h < 3*w || w < 4)) {
		return data, ctx.Err()
	}
	return b.withDecode(ctx, priority, uint64(len(data)), 0, func(opts archive.DecodeOptions) ([]byte, error) {
		return b.decodeImage(func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(data)), nil
		}, archive.MaxThumbnailPixels, priority, opts, thumbnailOptions{strip: strip, transcode: !strip})
	})
}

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
	rgba, ok := src.(*image.RGBA)
	img := straightPixels(src, ok && rgba.Opaque())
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
		draw.Draw(out, image.Rect(0, dst, w, dst+height), img, img.Rect.Min.Add(image.Pt(0, top)), draw.Src)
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
	weights := make([]float64, w)
	for x := range weights {
		weights[x] = 1 - .35*math.Abs(2*float64(x)/float64(w)-1)
	}
	for y := range h {
		left := 0.0
		row := img.Pix[y*img.Stride:][:w*4]
		for x := range w {
			p := row[4*x:]
			r, g, b := p[0], p[1], p[2]
			luma := float64(3*int(r)+6*int(g)+int(b)) / 10
			if x > 0 && x < w-1 && y > 0 {
				edge := math.Abs(luma-left) + math.Abs(luma-above[x])
				if edge > 55 {
					edge = 55
				}
				edges[y] += edge / 55
				if edge > 42 {
					edge = 42
				}
				d := (luma - 128) / 128
				chroma := max(r, g, b) - min(r, g, b)
				value := 2.2*edge/42 + .32*(1-d*d*d*d) + .18*(float64(min(chroma, 40))/40)
				detail[y] += value * weights[x]
			}
			left, above[x] = luma, luma
		}
	}
	return detail, edges
}
