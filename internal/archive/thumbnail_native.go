//go:build nativeimages

package archive

/*
#cgo LDFLAGS: -ljpeg -lpng -lz -lm
#include <stdint.h>
#include <stdlib.h>
#include <jmorecfg.h>
#define JPEG_BOX_SAMPLES 6
int mgJPEGDimensions(uintptr_t input, int *w, int *h);
unsigned long mgEncodeJPEG(uint8_t *pixels, int w, int h, int stride, int quality, uint8_t **output);
unsigned long mgJPEG(uintptr_t input, uint64_t size, uint8_t *pixels, int w, int h, int width, int height, int denom, int rowsOnly, int quality, uint8_t **output, uint64_t limit, void **pending);
int mgCheckJPEG(void *ptr, uintptr_t input);
int mgCheckLuma(void *ptr, uintptr_t input);
int mgProbeJPEG(void *probe, size_t end);
void mgStopProbe(void *probe);
size_t mgBandOverhead(void);
int mgPNG(uintptr_t input, uint8_t *pixels, int w, int h, int width, int height, int interlaced);
*/
import "C"

import (
	"bufio"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"runtime/cgo"
	"unsafe"
)

type thumbnailInput struct {
	io.Reader
	opts      DecodeOptions
	err       error
	readErr   error
	readBytes uint64
	wide      bool // IDCT frame still needs more than a 2:1 box reduction
	resize    bool
	luma      chan bool
	stopLuma  context.CancelFunc
}

// Zero disables the progressive scan buffer, not streaming JPEG decoding.
// Keep the original size in opts for the final length and ZIP checks.
func (in *thumbnailInput) jpegBufferSize() C.uint64_t {
	if in.opts.Size > MaxEncodedImageBytes {
		return 0
	}
	return C.uint64_t(in.opts.Size)
}

// ReadFull can discard the final error when a ZIP reader supplies its
// checksum together with the last bytes. Keep it across codec callbacks.
func (in *thumbnailInput) Read(p []byte) (int, error) {
	if in.readErr != nil {
		return 0, in.readErr
	}
	n, err := in.Reader.Read(p)
	in.readBytes += uint64(n)
	in.readErr = err
	return n, err
}

func (in *thumbnailInput) result(complete bool) error {
	if in.err != nil {
		return in.err
	}
	if in.opts.Size > 0 && in.readErr == nil && (complete || in.readBytes == in.opts.Size) {
		// Some ZIP streams report their checksum only on the next read.
		// Probe that byte even when the final scan lacks its marker.
		// Drain trailing padding only after a successful decode.
		if in.readBytes <= in.opts.Size && in.opts.Size-in.readBytes <= MaxEncodedImageBytes {
			_, _ = io.Copy(io.Discard, io.LimitReader(in, int64(in.opts.Size-in.readBytes)+1))
		}
	}
	if in.readErr != nil && in.readErr != io.EOF {
		return in.readErr
	}
	if complete && in.opts.Size > 0 && in.readBytes != in.opts.Size {
		return errors.New("encoded image size mismatch")
	}
	return nil
}

// Only libjpeg knows the scan type and sampling factors of this stream.
// Reserve memory after header validation but before allocating coefficients.
//
//export mgReserveJPEG
func mgReserveJPEG(input C.uintptr_t, bytes C.int64_t) C.int {
	in := cgo.Handle(input).Value().(*thumbnailInput)
	if in.opts.Reserve != nil {
		in.err = in.opts.Reserve(int64(bytes))
		if in.err != nil {
			return 0
		}
	}
	return 1
}

//export mgJPEGSingleThread
func mgJPEGSingleThread(input C.uintptr_t) {
	in := cgo.Handle(input).Value().(*thumbnailInput)
	if !in.resize && in.opts.RowThreads != nil {
		in.opts.RowThreads(false)
		in.opts.RowThreads = nil
	}
}

// The decoder owns the scan buffers. Join even after libjpeg unwinds on
// an error, before destroying the C memory pool or returning any pixels.
//
//export mgStartLuma
func mgStartLuma(input C.uintptr_t, ptr unsafe.Pointer) C.int {
	in := cgo.Handle(input).Value().(*thumbnailInput)
	if in.opts.RowThreads == nil || in.opts.RowThreads(true) < 2 {
		return 0
	}
	ctx := in.opts.Context
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, in.stopLuma = context.WithCancel(ctx)
	in.luma = make(chan bool, 1)
	go func() {
		worker := cgo.NewHandle(&thumbnailInput{opts: DecodeOptions{Context: ctx}})
		ok := C.mgCheckLuma(ptr, C.uintptr_t(worker))
		worker.Delete()
		in.luma <- ok != 0
	}()
	return 1
}

//export mgJoinLuma
func mgJoinLuma(input C.uintptr_t, success C.int) C.int {
	in := cgo.Handle(input).Value().(*thumbnailInput)
	if success == 0 {
		in.stopLuma()
	}
	ok := <-in.luma
	in.stopLuma()
	// The request may have been canceled while waiting for the last
	// batch. Preserve an earlier main-decoder error on the unwind path.
	if success == 0 || mgImageActive(input) == 0 || !ok {
		return 0
	}
	return 1
}

//export mgJPEGFrameLimit
func mgJPEGFrameLimit(input C.uintptr_t) {
	cgo.Handle(input).Value().(*thumbnailInput).err = ErrFullFrameLimit
}

// Buffered JPEG scans and highly compressed PNGs can decode many rows
// before the next read from the archive.
//
//export mgImageActive
func mgImageActive(input C.uintptr_t) C.int {
	in := cgo.Handle(input).Value().(*thumbnailInput)
	if in.opts.Context != nil {
		in.err = in.opts.Context.Err()
		if in.err != nil {
			return 0
		}
	}
	return 1
}

// The codecs borrow the handle and output pixels only for the synchronous call.
// Read from the archive in chunks without retaining a copy of the encoded page.
//
//export mgReadImage
func mgReadImage(input C.uintptr_t, buf *C.uint8_t, size C.size_t) C.size_t {
	return mgReadPipeline(input, buf, size, nil)
}

//export mgReadPipeline
func mgReadPipeline(input C.uintptr_t, buf *C.uint8_t, size C.size_t, probe unsafe.Pointer) C.size_t {
	r := cgo.Handle(input).Value().(io.Reader)
	dst := unsafe.Slice((*byte)(unsafe.Pointer(buf)), int(size))
	in, ok := r.(*thumbnailInput)
	canShare := ok && in.luma == nil && in.opts.Deferred == nil && in.opts.RowThreads != nil
	if probe != nil && canShare && in.opts.HasReadWorker != nil && in.opts.HasReadWorker() {
		n := in.readPipeline(dst, func(end int) bool {
			return C.mgProbeJPEG(probe, C.size_t(end)) != 0
		}, func() { C.mgStopProbe(probe) })
		if n == len(dst) || in.readErr != nil {
			return C.size_t(n)
		}
		// A page queued during input. The worker has stopped; we can
		// now return its slot and resume reading at the exact offset.
		dst = dst[n:]
		if in.opts.RowThreads(true) < 2 {
			in.opts.RowThreads = nil
			canShare = false
		}
	}
	// Inflating a progressive cover's scan buffer can take tens of
	// milliseconds. Let the smaller covers yield first. A wider
	// reduction still checks for waiting readers at mgStartLuma,
	// even when the codec can now finish the resize in rows.
	const chunk = 2 << 20
	if canShare && !in.wide {
		for len(dst) > chunk {
			n, err := io.ReadFull(in, dst[:chunk])
			dst = dst[n:]
			if err != nil || in.readErr != nil {
				return size - C.size_t(len(dst))
			}
			if in.opts.RowThreads(true) < 2 {
				in.opts.RowThreads = nil
				break
			}
		}
	}
	n, _ := io.ReadFull(r, dst)
	return size - C.size_t(len(dst)-n)
}

// The reader alone advances the ZIP stream. The worker may only read
// dst[:end] and must be gone before C can rewrite or free that buffer.
func (in *thumbnailInput) readPipeline(dst []byte, probe func(int) bool, stop func()) int {
	progress := make(chan int, 1)
	done := make(chan struct{})
	ctx := in.opts.Context
	go func() {
		defer close(done)
		for end := range progress {
			if (ctx != nil && ctx.Err() != nil) || !probe(end) {
				return
			}
		}
	}()
	defer func() {
		stop()
		close(progress)
		<-done
	}()

	const chunk = 512 << 10
	end := 0
	for end < len(dst) {
		n, err := io.ReadFull(in, dst[end:min(end+chunk, len(dst))])
		end += n
		// Drop any stale notification. With only one sender the next
		// send cannot block, even if the worker has already exited.
		select {
		case <-progress:
		default:
		}
		if end == len(dst) || err != nil || in.readErr != nil {
			break
		}
		if !in.wide && !in.opts.HasReadWorker() {
			break
		}
		progress <- end
	}
	return end
}

// MaxScaledPagePixels bounds JPEG with full-frame coefficients and opaque lossy WebP.
const MaxScaledPagePixels = 128_000_000

// MaxScanlinePixels allows larger PNG and JPEG on bounded row paths.
const MaxScanlinePixels = 192_000_000

// Both native encoders borrow a four-byte pixel buffer. A subimage can
// retain its parent's stride without padding after the last visible row.
func validEncodeBuffer(w, h, stride, length int) bool {
	return w <= 1800 && h <= 1800 && validPixelBuffer(w, h, stride, length)
}

func validPixelBuffer(w, h, stride, length int) bool {
	return w > 0 && h > 0 && w <= MaxThumbnailPixels/h && stride >= 4*w && stride <= 1<<30 &&
		int64(length) >= int64(stride)*int64(h-1)+int64(4*w)
}

func encodeRGBA(img *image.RGBA, quality int) ([]byte, error) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if !validEncodeBuffer(w, h, img.Stride, len(img.Pix)) {
		return nil, errors.New("invalid JPEG input")
	}
	var output *C.uint8_t
	n := C.mgEncodeJPEG((*C.uint8_t)(&img.Pix[0]), C.int(w), C.int(h), C.int(img.Stride), C.int(quality), &output)
	defer C.free(unsafe.Pointer(output))
	if n == 0 || n > 1<<31-1 {
		return nil, errors.New("cannot encode JPEG")
	}
	return C.GoBytes(unsafe.Pointer(output), C.int(n)), nil
}

func jpegScale(w, h, width, height int) (denom, sw, sh int) {
	denom = 1
	for denom < 8 && w/(2*denom) >= width && h/(2*denom) >= height {
		denom *= 2
	}
	return denom, (w + denom - 1) / denom, (h + denom - 1) / denom
}

func fullFrameJPEG(cfg image.Config) bool {
	return cfg.Width > C.JPEG_MAX_DIMENSION || cfg.Height > C.JPEG_MAX_DIMENSION
}

// libjpeg supports sampling layouts that image/jpeg cannot represent.
func jpegDimensions(r io.Reader) (image.Config, bool) {
	input := cgo.NewHandle(r)
	defer input.Delete()
	var w, h C.int
	if C.mgJPEGDimensions(C.uintptr_t(input), &w, &h) == 0 {
		return image.Config{}, false
	}
	return image.Config{Width: int(w), Height: int(h), ColorModel: color.YCbCrModel}, true
}

// TranscodeJPEG returns nil without consuming the input if row-wise
// conversion is unavailable. Large single-scan pages keep the same limits
// and header checks as DecodeThumbnail.
func TranscodeJPEG(r io.Reader, cfg image.Config, width, height, quality int, opts DecodeOptions) ([]byte, error) {
	w, h := cfg.Width, cfg.Height
	if width < 1 || height < 1 || width > 1800 || height > 1800 || w < width || h < height || w > MaxScanlinePixels/h || fullFrameJPEG(cfg) {
		return nil, nil
	}
	denom, sw, sh := jpegScale(w, h, width, height)
	if sw > 2*width || sh > 2*height {
		return nil, nil
	}
	var rowsOnly C.int
	if w > MaxThumbnailPixels/h && denom < 4 {
		return nil, nil
	}
	if w > MaxScaledPagePixels/h {
		rowsOnly = 1
	}
	in := &thumbnailInput{Reader: r, opts: opts}
	input := cgo.NewHandle(in)
	defer input.Delete()
	var output *C.uint8_t
	n := C.mgJPEG(C.uintptr_t(input), in.jpegBufferSize(), nil, C.int(w), C.int(h), C.int(width), C.int(height), C.int(denom), rowsOnly, C.int(quality), &output, C.uint64_t(opts.MaxJPEGBytes), nil)
	defer C.free(unsafe.Pointer(output))
	exceeded := opts.MaxJPEGBytes != 0 && uint64(n) > opts.MaxJPEGBytes
	if err := in.result(n != 0 && !exceeded); err != nil {
		return nil, err
	}
	if exceeded {
		return nil, ErrJPEGOutputLimit
	}
	if n == 0 || n > 1<<31-1 {
		return nil, errors.New("cannot transcode JPEG")
	}
	return C.GoBytes(unsafe.Pointer(output), C.int(n)), nil
}

// DecodeThumbnail reduces JPEG during IDCT and finishes modest reductions
// as rows arrive. The reader handles larger residual reductions.
func DecodeThumbnail(r io.Reader, format string, cfg image.Config, width, height int, opts DecodeOptions) (image.Image, error) {
	w, h := cfg.Width, cfg.Height
	if width < 1 || height < 1 || w < width || h < height || w > MaxScanlinePixels/h {
		return nil, errors.New("invalid thumbnail dimensions")
	}
	var rowsOnly C.int
	fullJPEG := fullFrameJPEG(cfg)
	if w > MaxThumbnailPixels/h && format != "png" {
		// Keep the output reduced even when the coefficient store is compact.
		if format != "jpeg" || w/4 < width || h/4 < height || fullJPEG {
			return nil, ErrFullFrameLimit
		}
		if w > MaxScaledPagePixels/h {
			rowsOnly = 1
		}
	}
	var interlaced C.int
	var wide, resize bool
	denom := 1
	switch format {
	case "jpeg":
		if fullJPEG {
			if opts.Reserve != nil {
				if err := opts.Reserve(int64(w) * int64(h) * 6); err != nil {
					return nil, err
				}
			}
			return jpeg.Decode(r)
		}
		var sw, sh int
		denom, sw, sh = jpegScale(w, h, width, height)
		wide = sw > 2*width || sh > 2*height
		if wide && (!opts.JPEGBox || sw > C.JPEG_BOX_SAMPLES*width || sh > C.JPEG_BOX_SAMPLES*height) {
			width, height = sw, sh
			resize = true // keep the slot for the caller's parallel resize
		}
		// Reserve the actual RGBA frame before allocating it. libjpeg
		// refines this estimate once it knows the scan layout.
		if opts.Reserve != nil {
			if err := opts.Reserve(int64(width) * int64(height) * 4); err != nil {
				return nil, err
			}
		}
	case "png":
		buffer := bufio.NewReader(r)
		header, err := buffer.Peek(29)
		if err != nil {
			return nil, err
		}
		// Each Adam7 pass fills disjoint pixels across multiple output
		// rows. Keep sums for the scaled image, never the large source.
		interlaced = C.int(header[28])
		if interlaced > 1 {
			return nil, errors.New("invalid PNG interlace method")
		}
		rows := 1
		if interlaced != 0 {
			rows = height
		}
		fullPNG := w > 1000000 || h > 1000000 || interlaced != 0 && int64(width)*int64(height)*5 >= int64(w)*int64(h)
		if w > MaxThumbnailPixels/h && (fullPNG || width > 1800 || height > 1800) {
			return nil, ErrFullFrameLimit
		}
		if !fullPNG && opts.RowThreads != nil {
			opts.RowThreads(false)
		}
		if opts.Reserve != nil {
			cost := int64(width)*int64(height)*4 + int64(w)*16 + int64(width)*int64(rows)*40 + (1 << 20)
			if fullPNG {
				cost = int64(w) * int64(h) * 8
			}
			if err := opts.Reserve(cost); err != nil {
				return nil, err
			}
		}
		if fullPNG {
			return png.Decode(buffer)
		}
		r = buffer
	default:
		return nil, errors.New("unsupported thumbnail format")
	}
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	in := &thumbnailInput{Reader: r, opts: opts, wide: wide, resize: resize}
	input := cgo.NewHandle(in)
	defer input.Delete()
	pixels := (*C.uint8_t)(&out.Pix[0])
	var ok C.int
	var pending unsafe.Pointer
	if format == "jpeg" {
		var dst *unsafe.Pointer
		if opts.Deferred != nil && denom == 8 {
			dst = &pending
		}
		ok = C.int(C.mgJPEG(C.uintptr_t(input), in.jpegBufferSize(), pixels, C.int(w), C.int(h), C.int(width), C.int(height), C.int(denom), rowsOnly, 0, nil, 0, dst))
	} else {
		ok = C.mgPNG(C.uintptr_t(input), pixels, C.int(w), C.int(h), C.int(width), C.int(height), interlaced)
	}
	if err := in.result(ok != 0); err != nil {
		C.free(pending)
		return nil, err
	}
	if ok == 0 {
		return nil, errors.New("cannot decode " + format + " thumbnail")
	}
	if pending != nil {
		*opts.Deferred = pendingJPEG(pending, int64(opts.Size)+int64(C.mgBandOverhead()))
	}
	return out, nil
}

func pendingJPEG(ptr unsafe.Pointer, size int64) *JPEGCheck {
	used := false
	return &JPEGCheck{
		Bytes: size,
		Close: func() { C.free(ptr); ptr = nil },
		Verify: func(ctx context.Context) error {
			if used || ptr == nil {
				return errors.New("JPEG check already consumed")
			}
			used = true
			in := &thumbnailInput{opts: DecodeOptions{Context: ctx}}
			h := cgo.NewHandle(in)
			defer h.Delete()
			if C.mgCheckJPEG(ptr, C.uintptr_t(h)) == 0 {
				if in.err != nil {
					return in.err
				}
				return ErrJPEGBand
			}
			return ctx.Err()
		},
	}
}
