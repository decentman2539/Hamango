package archive

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"io"
)

// ErrFullFrameLimit is deterministic for a given file and decoder version.
var ErrFullFrameLimit = errors.New("image too large for full-frame decoding")

// MaxThumbnailPixels limits uploads and unbudgeted full-frame decodes.
const MaxThumbnailPixels = 32_000_000

// MaxEncodedImageBytes bounds buffered AVIF, WebP and progressive JPEG inputs.
const MaxEncodedImageBytes = 32 << 20

func readEncodedImage(r io.Reader, size uint64) ([]byte, error) {
	if size > MaxEncodedImageBytes {
		return nil, errors.New("encoded image too large")
	}
	if size > 0 {
		// Leave room for the final read. ZIP verifies the CRC at EOF, even
		// when the preceding read has already returned the declared length.
		var buf bytes.Buffer
		buf.Grow(int(size) + bytes.MinRead)
		n, err := buf.ReadFrom(io.LimitReader(r, int64(size)+1))
		if err != nil {
			return nil, err
		}
		if uint64(n) != size {
			return nil, errors.New("encoded image size mismatch")
		}
		return buf.Bytes(), nil
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxEncodedImageBytes+1))
	if err == nil && (len(data) == 0 || len(data) > MaxEncodedImageBytes) {
		return nil, errors.New("invalid encoded image size")
	}
	return data, err
}

// DecodeOptions supplies the archive entry length and the reader's admission
// and cancellation policy. Unknown lengths use the streaming decoder.
type DecodeOptions struct {
	Context       context.Context
	Size          uint64
	Reserve       func(int64) error
	LargeWebP     func() error            // admit a large lossless source only for a reduced preview
	RowThreads    func(parallel bool) int // recheck idle capacity during input and before starting row workers
	HasReadWorker func() bool             // check the second slot during JPEG input without releasing it
	JPEGBox       bool                    // allow wider row reductions when the caller uses a two-pass box filter
	MaxJPEGBytes  uint64                  // inclusive limit for row transcoding, zero means unlimited
	Deferred      **JPEGCheck             // optional output for first-scan previews only
	Profile       *ColorProfile           // optional colour information for rendering
}

// JPEGCheck owns the remaining independent bands of a provisional preview.
// Verify once before caching. Always Close, even if the preview is abandoned.
type JPEGCheck struct {
	Bytes  int64
	Verify func(context.Context) error
	Close  func()
}

var ErrJPEGOutputLimit = errors.New("JPEG output exceeds byte limit")
var ErrJPEGBand = errors.New("invalid progressive JPEG band")

// ImageHeader leaves the page ready for decoding unless consumed is true.
func ImageHeader(r *bufio.Reader) (cfg image.Config, format string, orientation int, consumed bool, err error) {
	return DecodeOptions{}.ImageHeader(r)
}

func (opts DecodeOptions) ImageHeader(r *bufio.Reader) (cfg image.Config, format string, orientation int, consumed bool, err error) {
	header, peekErr := r.Peek(r.Size())
	if peekErr != nil && peekErr != io.EOF {
		err = peekErr
		return
	}
	cfg, format, err = image.DecodeConfig(bytes.NewReader(header))
	if format == "jpeg" {
		if err == nil {
			orientation = opts.JPEGOrientation(bytes.NewReader(header))
		}
		if orientation == 0 && peekErr == nil {
			cfg, orientation, consumed, err = opts.longJPEGHeader(r)
		}
		if _, unsupported := err.(jpeg.UnsupportedError); unsupported && !consumed {
			if native, ok := jpegDimensions(r); ok {
				return native, format, orientation, true, nil
			}
		}
		return
	}
	if err != nil {
		var input io.Reader = r
		if format == "avif" {
			if opts.Size > MaxEncodedImageBytes {
				err = errAVIFTooLarge
				return
			}
			if opts.Reserve != nil {
				size := opts.Size
				if size == 0 {
					size = MaxEncodedImageBytes
				}
				if err = opts.Reserve(int64(size)); err != nil {
					return
				}
			}
			input = boundedAVIF(r)
		}
		cfg, format, err = image.DecodeConfig(input)
		consumed = true
	}
	return
}

// DecodeConfig and EXIF can stop at different markers. Save what either
// parser reads so a long header need not restart archive decompression.
func (opts DecodeOptions) longJPEGHeader(r *bufio.Reader) (image.Config, int, bool, error) {
	var prefix bytes.Buffer
	limited := &io.LimitedReader{R: r, N: 64 << 10}
	// A complete ICC may span four or more APP2 markers. Only rendering
	// needs the extra replay space; dimension probes keep the 64 KiB cap.
	if opts.Profile != nil {
		limited.N += maxICCBytes
	}
	probe := io.TeeReader(limited, &prefix)
	cfg, err := jpeg.DecodeConfig(probe)
	orientation := 0
	if err == nil {
		orientation = opts.JPEGOrientation(io.MultiReader(bytes.NewReader(prefix.Bytes()), probe))
	}
	// Move the unread tail into the replay reader. Its buffer and the
	// new reader's buffer must be independent, including after Reset.
	tail := *r
	*r = *bufio.NewReaderSize(io.MultiReader(bytes.NewReader(prefix.Bytes()), &tail), r.Size())
	if limited.N == 0 && (err != nil || orientation == 0) {
		if err != nil {
			cfg, err = jpeg.DecodeConfig(r)
		} else {
			orientation = opts.JPEGOrientation(r)
		}
		return cfg, orientation, true, err
	}
	return cfg, orientation, false, err
}

// The portable AVIF codec calls io.ReadAll even for DecodeConfig. Reject
// excess input instead of handing the decoder a truncated image.
func boundedAVIF(r io.Reader) io.Reader {
	return &avifInput{R: r, N: MaxEncodedImageBytes + 1}
}

type avifInput io.LimitedReader

var errAVIFTooLarge = errors.New("encoded AVIF too large")

func (r *avifInput) Read(p []byte) (int, error) {
	n, err := (*io.LimitedReader)(r).Read(p)
	if r.N == 0 {
		return n, errAVIFTooLarge
	}
	return n, err
}

func JPEGOrientation(stream io.Reader) int {
	return DecodeOptions{}.JPEGOrientation(stream)
}

// A profile may follow EXIF. Only rendering needs to continue past the
// orientation tag. Commit the profile once the entire header is available.
func (opts DecodeOptions) JPEGOrientation(stream io.Reader) int {
	r := bufio.NewReader(stream)
	var profile jpegParts
	var components byte
	orientation := 0
	var signature [2]byte
	if _, err := io.ReadFull(r, signature[:]); err != nil || signature != [2]byte{0xff, 0xd8} {
		return 0
	}
	for {
		prefix, err := r.ReadByte()
		if err != nil || prefix != 0xff {
			return 0
		}
		marker, err := r.ReadByte()
		for marker == 0xff && err == nil {
			marker, err = r.ReadByte()
		}
		if err == nil && marker == 0xda {
			if opts.Profile != nil {
				p := profile.complete()
				switch {
				case components == 1 && p.Gray(), components == 3 && p.space() == "RGB ", components == 4 && p.CMYK():
					*opts.Profile = p
				default:
					*opts.Profile = ColorProfile{}
				}
			}
			return max(1, orientation)
		}
		if err != nil || marker == 0xd9 {
			return 0
		}
		var length [2]byte
		if _, err = io.ReadFull(r, length[:]); err != nil {
			return 0
		}
		size := int(binary.BigEndian.Uint16(length[:])) - 2
		if size < 0 {
			return 0
		}
		// Reject mismatched profiles before a CMYK or gray decoder
		// turns the source into what now looks like an RGB image.
		if opts.Profile != nil && marker >= 0xc0 && marker <= 0xc2 && size >= 6 {
			if frame, err := r.Peek(6); err == nil {
				components = frame[5]
			}
		}
		if marker == 0xe1 && orientation == 0 {
			data := make([]byte, size)
			if _, err = io.ReadFull(r, data); err != nil {
				return 0
			}
			orientation = exifOrientation(data)
			if orientation != 0 && opts.Profile == nil {
				return orientation
			}
		} else if marker == 0xe2 && opts.Profile != nil {
			if err := profile.readPart(r, size); err != nil {
				return 0
			}
		} else if _, err = r.Discard(size); err != nil {
			return 0
		}
	}
}

func exifOrientation(data []byte) int {
	if len(data) < 14 || string(data[:6]) != "Exif\x00\x00" {
		return 0
	}
	tiff := data[6:]
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	offset := order.Uint32(tiff[4:8])
	if order.Uint16(tiff[2:4]) != 42 || offset < 8 || offset > uint32(len(tiff)-2) {
		return 0
	}
	entries := tiff[offset:]
	count := int(order.Uint16(entries))
	entries = entries[2:]
	for i := 0; i < count && len(entries) >= 12; i++ {
		if order.Uint16(entries) == 0x112 && order.Uint16(entries[2:]) == 3 && order.Uint32(entries[4:]) == 1 {
			value := int(order.Uint16(entries[8:]))
			if value >= 1 && value <= 8 {
				return value
			}
		}
		entries = entries[12:]
	}
	return 0
}
