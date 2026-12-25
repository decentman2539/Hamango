package reader

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"time"

	"hamango/internal/archive"
)

var ErrPageConversion = errors.New("cannot convert page image to PNG")

// PNGPage is the full-resolution compatibility path for Web and Mihon.
// PNG originals (including animation) never enter the render queue.
func (c *Covers) PNGPage(ctx context.Context, path string, page int, version string) (io.ReadCloser, error) {
	source, err := archive.LookupPage(ctx, path, page)
	if err != nil {
		return nil, err
	}
	if source.Kind == "image/png" {
		return source.Stream()
	}
	defer source.Close()
	size, window := source.PreviewBytes()
	if source.Kind == "application/json" || size > archive.MaxEncodedImageBytes {
		return nil, ErrPageConversion
	}
	data, err := c.budget.run(ctx, version, readingPage, func() ([]byte, error) {
		return c.budget.withDecode(ctx, readingPage, size, window, func(opts archive.DecodeOptions) ([]byte, error) {
			return convertPNG(source.Open, opts)
		})
	})
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

type pngOutput struct {
	ctx context.Context
	buf bytes.Buffer
}

func (w *pngOutput) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.buf.Write(p)
}

func convertPNG(open func() (io.ReadCloser, error), opts archive.DecodeOptions) (data []byte, err error) {
	ctx := opts.Context
	started := time.Now()
	var format string
	var cfg image.Config
	var decode, encode time.Duration
	defer func() {
		codecResult(ctx, started, err, format, "convert_png", cfg, opts.Size, len(data), decode, encode)
	}()
	// A canceled PDF renderer can report a process exit error. Other readers
	// sharing this job must retry with their own live context.
	defer func() {
		if ctx.Err() != nil {
			data, err = nil, ctx.Err()
		}
	}()
	if opts.Reserve != nil {
		// Opening a PDF materializes its raster before we know the dimensions.
		if err := opts.Reserve(16 << 20); err != nil {
			return nil, err
		}
	}
	stream, err := open()
	if err != nil {
		return nil, err
	}
	input := &io.LimitedReader{R: pageInput{ctx, stream}, N: archive.MaxEncodedImageBytes + 1}
	reader := bufio.NewReader(input)
	var profile archive.ColorProfile
	opts.Profile = &profile
	cfg, format, _, consumed, err := opts.ImageHeader(reader)
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > archive.MaxThumbnailPixels/cfg.Height {
		stream.Close()
		if errors.Is(err, errDecodeGrowth) {
			return nil, err
		}
		return nil, ErrPageConversion
	}
	if opts.Reserve != nil {
		// Full decoded frame, codec scratch space and growing PNG output.
		cost := int64(cfg.Width*cfg.Height) * 12
		if format == "avif" || format == "webp" {
			cost += archive.MaxEncodedImageBytes
		}
		if err := opts.Reserve(cost); err != nil {
			stream.Close()
			return nil, err
		}
	}
	if consumed {
		stream.Close()
		stream, err = open()
		if err != nil {
			return nil, err
		}
		input.R, input.N = pageInput{ctx, stream}, archive.MaxEncodedImageBytes+1
		reader.Reset(input)
	}
	decodeStart := time.Now()
	var bitmap image.Image
	switch {
	case format == "avif":
		bitmap, err = opts.DecodeAVIF(reader, cfg.Width, cfg.Height, 1)
	case format == "jpeg" && profile.CMYK():
		bitmap, err = archive.DecodeThumbnail(reader, format, cfg, cfg.Width, cfg.Height, opts)
	case format == "webp":
		bitmap, err = archive.DecodeWebP(reader, cfg.Width, cfg.Height, opts)
	default:
		bitmap, _, err = image.Decode(reader)
	}
	decode = time.Since(decodeStart)
	if err == nil {
		// Validate trailing data, ZIP CRC and unknown-length entries.
		_, err = io.Copy(io.Discard, reader)
	}
	stream.Close()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || input.N == 0 {
		return nil, ErrPageConversion
	}
	encodeStart := time.Now()
	chunk := profile.PNGChunk(bitmap)
	if chunk == nil && profile.NeedsConversion(bitmap, false) {
		img := straightPixels(bitmap, false)
		if profile.Convert(img) {
			bitmap = img
		}
	}
	out := pngOutput{ctx: ctx}
	// Reserve space up front. Move just the signature and IHDR instead
	// of copying a potentially large compressed page to insert the ICC.
	out.buf.Write(chunk)
	err = png.Encode(&out, bitmap)
	encode = time.Since(encodeStart)
	if err != nil {
		return nil, err
	}
	data = out.buf.Bytes()
	if len(chunk) > 0 {
		const header = 33
		copy(data[:header], data[len(chunk):len(chunk)+header])
		copy(data[header:], chunk)
	}
	return data, ctx.Err()
}
