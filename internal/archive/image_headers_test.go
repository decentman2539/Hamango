package archive

import (
	"bufio"
	"bytes"
	"encoding/binary"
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

func TestJPEGProfileSegments(t *testing.T) {
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 24, 32)), nil); err != nil {
		t.Fatal(err)
	}
	raw := encoded.Bytes()
	part := func(index, count byte, payload []byte) []byte {
		b := binary.BigEndian.AppendUint16([]byte{0xff, 0xe2}, uint16(len(payload)+16))
		b = append(b, "ICC_PROFILE\x00"...)
		return append(append(b, index, count), payload...)
	}
	rgb := make([]byte, 68000)
	binary.BigEndian.PutUint32(rgb, uint32(len(rgb)))
	copy(rgb[16:], "RGB XYZ ")
	copy(rgb[36:], "acsp")
	first, last := part(1, 2, rgb[:34000]), part(2, 2, rgb[34000:])
	cmyk := bytes.Clone(rgb[:34000])
	copy(cmyk[16:], "CMYK")
	big := make([]byte, 60000)
	copy(big, rgb)
	binary.BigEndian.PutUint32(big, uint32(len(big)*5))
	for _, tc := range []struct {
		name  string
		parts [][]byte
		keep  bool
	}{
		{"out of order", [][]byte{last, first}, true},
		{"missing", [][]byte{first}, false},
		{"duplicate", [][]byte{first, first, last}, false},
		{"bad index", [][]byte{part(0, 2, rgb[:34000]), last}, false},
		{"wrong color space", [][]byte{part(1, 2, cmyk), last}, false},
		{"size mismatch", [][]byte{first, part(2, 2, rgb[34001:])}, false},
		{"over budget", [][]byte{part(1, 5, big), part(2, 5, big), part(3, 5, big), part(4, 5, big), part(5, 5, big)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := bytes.Join([][]byte{raw[:2], bytes.Join(tc.parts, nil), raw[2:]}, nil)
			var profile ColorProfile
			opts := DecodeOptions{Profile: &profile}
			_, _, orientation, reopen, err := opts.ImageHeader(bufio.NewReader(bytes.NewReader(page)))
			if reopen && orientation == 0 {
				orientation = opts.JPEGOrientation(bytes.NewReader(page))
			}
			if err != nil || orientation != 1 {
				t.Fatalf("unreadable JPEG: orientation %d, %v", orientation, err)
			}
			want := raw
			if tc.keep {
				want = bytes.Join([][]byte{raw[:2], part(1, 2, rgb[:65519]), part(2, 2, rgb[65519:]), raw[2:]}, nil)
			}
			if !bytes.Equal(profile.JPEG(raw), want) {
				t.Fatalf("wrong profile, want preserved=%v", tc.keep)
			}
		})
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

func TestAVIFPrimaryProfile(t *testing.T) {
	v, err := Open("../reader/testdata/colors-avif.cbz")
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	f, err := v.Pages[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	// Replace the primary image's nclx with an ICC property, preserving
	// property indexes and moving the media payload by the same amount.
	icc := make([]byte, 160)
	binary.BigEndian.PutUint32(icc, uint32(len(icc)))
	copy(icc[16:], "RGB XYZ ")
	copy(icc[36:], "acsp")
	off := bytes.Index(data, []byte("colrnclx")) + 4
	delta := uint32(len(icc) + 4 - 11)
	for _, name := range []string{"meta", "iprp", "ipco", "colr"} {
		b := data[bytes.Index(data, []byte(name))-4:]
		binary.BigEndian.PutUint32(b, binary.BigEndian.Uint32(b)+delta)
	}
	loc := data[bytes.Index(data, []byte("iloc"))+18:]
	binary.BigEndian.PutUint32(loc, binary.BigEndian.Uint32(loc)+delta)
	data = bytes.Join([][]byte{data[:off], []byte("prof"), icc, data[off+11:]}, nil)
	var p ColorProfile
	opts := DecodeOptions{Size: uint64(len(data)), Profile: &p}
	if _, err := opts.DecodeAVIF(bytes.NewReader(data), 128, 80, 1); err != nil || !bytes.Equal(p.icc, icc) {
		t.Fatalf("lost primary profile: %v", err)
	}
}
