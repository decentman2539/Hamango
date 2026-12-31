// Package crosspage detects and renders comic pages split across a scan seam.
package crosspage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"io"
	"math"
	"strings"

	"hamango/internal/archive"
)

const (
	AlgorithmVersion = "cross-page-v1"
	maxEncoded       = 32 << 20
	maxSampleWidth   = 480
	seamBand         = 8
	maxGapPixels     = 32
	maxOffsetY       = 6
	minGapGain       = 0.03
)

type Candidate struct {
	FirstPage   int     `json:"firstPage"`
	SecondPage  int     `json:"secondPage"`
	Direction   string  `json:"direction"` // ltr or rtl; visual left-to-right order
	LeftCrop    int     `json:"leftCrop"`
	RightCrop   int     `json:"rightCrop"`
	OffsetY     int     `json:"offsetY"`
	Gap         int     `json:"gap"`
	Confidence  float64 `json:"confidence"`
	NeedsReview bool    `json:"needsReview"`
}

type sample struct {
	pixels []float64
	width  int
	height int
	scaleX float64
	scaleY float64
}

func Detect(ctx context.Context, path string, pages int, skip map[int]bool) ([]Candidate, error) {
	if pages < 2 {
		return []Candidate{}, nil
	}
	result := make([]Candidate, 0)
	var previous *sample
	for page := 1; page <= pages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if skip[page] {
			previous = nil
			continue
		}
		current, err := readSample(ctx, path, page)
		if err != nil {
			// A single corrupt page must not hide candidates in the rest of the book.
			previous = nil
			continue
		}
		if previous != nil {
			if candidate, ok := compare(*previous, *current, page-1, page); ok {
				result = append(result, candidate)
			}
		}
		previous = current
	}
	return result, nil
}

func readSample(ctx context.Context, path string, page int) (*sample, error) {
	stream, format, err := archive.OpenPage(ctx, path, page)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	data, err := io.ReadAll(io.LimitReader(stream, maxEncoded+1))
	if err != nil || len(data) == 0 || len(data) > maxEncoded {
		if err == nil {
			err = errors.New("cross-page image is too large")
		}
		return nil, err
	}
	cfg, decodedFormat, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if format == "" {
		format = decodedFormat
	}
	if cfg.Width < 2 || cfg.Height < 2 || int64(cfg.Width)*int64(cfg.Height) > 64_000_000 {
		return nil, errors.New("cross-page image dimensions are unsupported")
	}
	width := min(maxSampleWidth, cfg.Width)
	height := max(1, int(float64(cfg.Height)*float64(width)/float64(cfg.Width)))
	img, err := archive.DecodeThumbnail(bytes.NewReader(data), strings.TrimPrefix(format, "image/"), cfg, width, height, archive.DecodeOptions{Context: ctx, Size: uint64(len(data))})
	if err != nil {
		// The portable decoder accepts the registered standard formats and is a
		// useful fallback for uncommon MIME labels from archive entries.
		img, _, err = image.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return nil, err
	}
	if img.Bounds().Dx() != width || img.Bounds().Dy() != height {
		img = resizeNearest(img, width, height)
	}
	gray := make([]float64, width*height)
	bounds := img.Bounds()
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			r, g, b, _ := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
			gray[y*width+x] = (0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)) / 65535
		}
	}
	return &sample{pixels: gray, width: width, height: height, scaleX: float64(cfg.Width) / float64(width), scaleY: float64(cfg.Height) / float64(height)}, nil
}

func compare(a, b sample, first, second int) (Candidate, bool) {
	best := Candidate{FirstPage: first, SecondPage: second, Confidence: -1}
	for _, direction := range []string{"ltr", "rtl"} {
		left, right := a, b
		if direction == "rtl" {
			left, right = b, a
		}
		gapLimit := min(maxGapPixels, max(0, int(math.Ceil(float64(maxGapPixels)/right.scaleX))))
		for leftCrop := 0; leftCrop <= 16; leftCrop += 4 {
			for rightCrop := 0; rightCrop <= 16; rightCrop += 4 {
				if left.width-leftCrop < 16 || right.width-rightCrop < 16 {
					continue
				}
				for offset := -maxOffsetY; offset <= maxOffsetY; offset++ {
					baseScore, _, _, _, _ := seamScore(left, right, leftCrop, rightCrop, offset, 0)
					for gap := 0; gap <= gapLimit; gap++ {
						score, activity, patch, line, columns := seamScore(left, right, leftCrop, rightCrop, offset, gap)
						if gap > 0 && score < baseScore+minGapGain {
							continue
						}
						if activity < .08 || patch > .20 || line < .48 || columns < .10 {
							continue
						}
						if score > best.Confidence {
							best = Candidate{FirstPage: first, SecondPage: second, Direction: direction, LeftCrop: int(math.Round(float64(leftCrop) * left.scaleX)), RightCrop: int(math.Round(float64(rightCrop) * right.scaleX)), OffsetY: int(math.Round(float64(offset) * left.scaleY)), Gap: int(math.Round(float64(gap) * right.scaleX)),
								Confidence: score}
							if best.Gap > maxGapPixels {
								best.Gap = maxGapPixels
							}
							best.NeedsReview = activity < .05 || patch > .28 || line < .42 || score < .68
						}
						// A high score at one gap is enough; larger gaps only add noise.
						if activity > .08 && patch < .14 && line > .72 && score > .88 {
							break
						}
					}
				}
			}
		}
	}
	if best.Confidence < .80 || best.Confidence < 0 {
		return Candidate{}, false
	}
	// Very wide crops and border-only matches are review-only. This keeps
	// ordinary facing pages from becoming an automatic stitched frame.
	best.NeedsReview = best.NeedsReview || best.LeftCrop+best.RightCrop > 36 || best.Gap > 20 || best.Confidence < .8
	return best, true
}

func seamScore(left, right sample, leftCrop, rightCrop, offset, gap int) (score, activity, patch, line, column float64) {
	h := min(left.height, right.height)
	const band = seamBand
	rows := 0
	var sumDiff, sumGrad, sumEdge float64
	var leftMean, rightMean float64
	for y := 2; y < h-2; y += 4 {
		ry := y + offset
		if ry < 2 || ry >= h-2 {
			continue
		}
		rows++
		for i := 0; i < band; i++ {
			if left.width-leftCrop-i-1 < 0 || rightCrop+i+gap >= right.width {
				continue
			}
			lx := left.width - 1 - leftCrop - i
			rx := rightCrop + i + gap
			lv := left.pixels[y*left.width+lx]
			rv := right.pixels[ry*right.width+rx]
			sumDiff += math.Abs(lv - rv)
			leftMean += lv
			rightMean += rv
			le := math.Abs(left.pixels[y*left.width+lx] - left.pixels[(y-1)*left.width+lx])
			re := math.Abs(right.pixels[ry*right.width+rx] - right.pixels[(ry-1)*right.width+rx])
			sumGrad += math.Abs(le - re)
			sumEdge += math.Min(1, le*5) * math.Min(1, re*5)
		}
	}
	if rows == 0 {
		return 0, 0, 1, 0, 0
	}
	denom := float64(rows * band)
	patch = fmin(1, sumDiff/denom*1.15)
	line = fmax(0, 1-fmin(1, sumGrad/denom*1.5))
	activity = fmin(1, sumEdge/denom*1.5)
	meanDiff := math.Abs(leftMean/denom - rightMean/denom)
	column = fmax(0, 1-fmin(1, meanDiff*2))
	score = .38*line + .27*(1-patch) + .2*column + .15*activity
	return
}

func resizeNearest(src image.Image, width, height int) image.Image {
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	s := src.Bounds()
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			out.Set(x, y, src.At(s.Min.X+x*s.Dx()/width, s.Min.Y+y*s.Dy()/height))
		}
	}
	return out
}

func Render(ctx context.Context, path string, candidate Candidate) ([]byte, error) {
	if candidate.FirstPage < 1 || candidate.SecondPage != candidate.FirstPage+1 || candidate.Direction == "" {
		return nil, errors.New("invalid cross-page candidate")
	}
	leftPage, rightPage := candidate.FirstPage, candidate.SecondPage
	if candidate.Direction == "rtl" {
		leftPage, rightPage = rightPage, leftPage
	} else if candidate.Direction != "ltr" {
		return nil, errors.New("invalid cross-page direction")
	}
	left, err := decodeFull(ctx, path, leftPage)
	if err != nil {
		return nil, err
	}
	right, err := decodeFull(ctx, path, rightPage)
	if err != nil {
		return nil, err
	}
	left = cropSide(left, candidate.LeftCrop, false)
	right = cropSide(right, candidate.RightCrop, true)
	gap := max(0, min(candidate.Gap, maxGapPixels))
	if candidate.OffsetY > 0 {
		left = shiftVertical(left, candidate.OffsetY)
	} else if candidate.OffsetY < 0 {
		right = shiftVertical(right, -candidate.OffsetY)
	}
	height := max(left.Bounds().Dy(), right.Bounds().Dy())
	canvas := image.NewRGBA(image.Rect(0, 0, left.Bounds().Dx()+gap+right.Bounds().Dx(), height))
	draw.Draw(canvas, image.Rect(0, 0, canvas.Bounds().Dx(), height), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.Draw(canvas, image.Rect(0, 0, left.Bounds().Dx(), left.Bounds().Dy()), left, left.Bounds().Min, draw.Over)
	rightX := left.Bounds().Dx() + gap
	draw.Draw(canvas, image.Rect(rightX, 0, rightX+right.Bounds().Dx(), right.Bounds().Dy()), right, right.Bounds().Min, draw.Over)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return archive.EncodeJPEG(canvas, 88)
}

func decodeFull(ctx context.Context, path string, page int) (image.Image, error) {
	stream, _, err := archive.OpenPage(ctx, path, page)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	data, err := io.ReadAll(io.LimitReader(stream, maxEncoded+1))
	if err != nil || len(data) == 0 || len(data) > maxEncoded {
		if err == nil {
			err = errors.New("cross-page image is too large")
		}
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode cross-page image: %w", err)
	}
	return img, nil
}

func cropSide(src image.Image, crop int, right bool) image.Image {
	crop = max(0, min(crop, src.Bounds().Dx()-1))
	if crop == 0 {
		return src
	}
	b := src.Bounds()
	if right {
		b.Min.X += crop
	} else {
		b.Max.X -= crop
	}
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), src, b.Min, draw.Src)
	return out
}

func shiftVertical(src image.Image, offset int) image.Image {
	if offset <= 0 {
		return src
	}
	b := src.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()+offset))
	draw.Draw(out, image.Rect(0, offset, b.Dx(), b.Dy()+offset), src, b.Min, draw.Over)
	return out
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func fmin(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
func fmax(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
