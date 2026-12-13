package archive

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"io"
)

// MaxThumbnailPixels limits uploaded images and decoders that may need a full frame.
const MaxThumbnailPixels = 32_000_000

// MaxEncodedImageBytes is the native AVIF and WebP input limit.
const MaxEncodedImageBytes = 32 << 20

// DecodeOptions supplies the archive entry length and the reader's admission
// and cancellation policy. Unknown lengths use the streaming decoder.
type DecodeOptions struct {
	Context context.Context
	Size    uint64
	Reserve func(int64) error
}

// ImageHeader leaves the page ready for decoding when its header fits in
// the buffer. For longer headers, the caller must reopen before decoding.
func ImageHeader(r *bufio.Reader) (cfg image.Config, format string, orientation int, consumed bool, err error) {
	header, peekErr := r.Peek(r.Size())
	if peekErr != nil && peekErr != io.EOF {
		err = peekErr
		return
	}
	cfg, format, err = image.DecodeConfig(bytes.NewReader(header))
	if err != nil {
		cfg, format, err = image.DecodeConfig(r)
		consumed = true
		return // The backing array of header is no longer valid.
	}
	if format == "jpeg" {
		orientation = JPEGOrientation(bytes.NewReader(header))
		if orientation == 0 {
			orientation = JPEGOrientation(r)
			consumed = true
		}
	}
	return
}

// JPEG may contain multiple APP1 segments. Read only EXIF records, stopping
// at the first scan so compressed pixels are never searched as metadata.
func JPEGOrientation(stream io.Reader) int {
	r := bufio.NewReader(stream)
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
			return 1 // The complete header has no orientation tag.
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
		if marker == 0xe1 {
			data := make([]byte, size)
			if _, err = io.ReadFull(r, data); err != nil {
				return 0
			}
			if orientation := exifOrientation(data); orientation != 0 {
				return orientation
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
