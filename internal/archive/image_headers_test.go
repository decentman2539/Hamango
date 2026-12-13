package archive

import (
	"bufio"
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"testing"
)

func TestAVIFHeaderReservesBeforeReadingPastPrefix(t *testing.T) {
	page := make([]byte, 64<<10)
	copy(page, "\x00\x00\x00\x18ftypavif")
	stream := &measuredPage{Reader: bytes.NewReader(page)}
	blocked := errors.New("out of memory")
	opts := DecodeOptions{Size: uint64(len(page)), Reserve: func(n int64) error {
		if n < int64(len(page)) {
			t.Fatal("short input reservation")
		}
		return blocked
	}}
	_, _, _, _, err := opts.ImageHeader(bufio.NewReader(stream))
	if !errors.Is(err, blocked) || stream.bytes > 4096 {
		t.Fatalf("probe read %d bytes with reservation denied: %v", stream.bytes, err)
	}
}

func TestJPEGHeaderPreservesInputAndOrientation(t *testing.T) {
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewGray(image.Rect(0, 0, 80, 40)), nil); err != nil {
		t.Fatal(err)
	}
	rotate := []byte{0xff, 0xe1, 0, 34, 'E', 'x', 'i', 'f', 0, 0,
		'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 1, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
	probe := bufio.NewReader(nil)
	for _, tc := range []struct {
		padding, orientation, maxRead int
	}{
		{8192, 6, 16 << 10},
		{62000, 1, 64 << 10},
		{0, 1, 4096},  // A prior long header must not increase ordinary reads.
		{96000, 6, 0}, // Beyond the replay budget, reopening is allowed.
	} {
		var page bytes.Buffer
		page.Write(encoded.Bytes()[:2])
		for remaining := tc.padding; remaining > 0; {
			n := min(remaining, 62000)
			page.Write([]byte{0xff, 0xe2, byte((n + 2) >> 8), byte(n + 2)})
			page.Write(make([]byte, n))
			remaining -= n
		}
		if tc.orientation == 6 {
			page.Write(rotate)
		}
		page.Write(encoded.Bytes()[2:])
		page.Write(make([]byte, 128<<10))
		stream := &measuredPage{Reader: bytes.NewReader(page.Bytes())}
		probe.Reset(stream)
		cfg, format, direction, reopen, err := ImageHeader(probe)
		if err != nil || format != "jpeg" || cfg.Width != 80 || cfg.Height != 40 {
			t.Fatalf("padding %d: %s %+v %v", tc.padding, format, cfg, err)
		}
		if tc.maxRead > 0 && (reopen || stream.bytes > tc.maxRead) {
			t.Errorf("padding %d: reopen=%v after %d bytes", tc.padding, reopen, stream.bytes)
		}
		if reopen && direction == 0 {
			direction = JPEGOrientation(bytes.NewReader(page.Bytes()))
		}
		if direction != tc.orientation {
			t.Errorf("padding %d: direction=%d, want %d", tc.padding, direction, tc.orientation)
		}
		if !reopen {
			all, err := io.ReadAll(probe)
			if err != nil || !bytes.Equal(all, page.Bytes()) {
				t.Fatalf("padding %d: changed page stream (%v)", tc.padding, err)
			}
		}
	}
	// A JFIF decoder can report dimensions at SOF, before a late EXIF tag.
	// A truncated APP1 segment must not silently become orientation 1.
	scan := bytes.Index(encoded.Bytes(), []byte{0xff, 0xda})
	if scan < 0 {
		t.Fatal("missing first scan")
	}
	var late bytes.Buffer
	late.Write([]byte{0xff, 0xd8, 0xff, 0xe0, 0, 7, 'J', 'F', 'I', 'F', 0})
	late.Write(encoded.Bytes()[2:scan])
	late.Write([]byte{0xff, 0xe2, 0x20, 2})
	late.Write(make([]byte, 8192))
	late.Write(rotate)
	probe.Reset(bytes.NewReader(late.Bytes()[:late.Len()-12]))
	if _, _, direction, _, _ := ImageHeader(probe); direction != 0 {
		t.Fatalf("direction %d for incomplete EXIF", direction)
	}
	late.Write(encoded.Bytes()[scan:])
	probe.Reset(bytes.NewReader(late.Bytes()))
	if _, _, direction, reopen, err := ImageHeader(probe); err != nil || reopen || direction != 6 {
		t.Fatalf("late EXIF: direction %d, reopen %v: %v", direction, reopen, err)
	}
}
