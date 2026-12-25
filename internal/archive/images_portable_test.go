//go:build !nativeimages

package archive

import (
	"bufio"
	"bytes"
	"testing"
)

func TestPortableAVIFReadLimit(t *testing.T) {
	// The AVIF dependency reads the entire input even for DecodeConfig.
	data := make([]byte, MaxEncodedImageBytes+(1<<20))
	copy(data, "\x00\x00\x00\x18ftypavif")
	header := &measuredPage{Reader: bytes.NewReader(data)}
	_, _, _, _, err := ImageHeader(bufio.NewReader(header))
	if err == nil || header.bytes > MaxEncodedImageBytes+1 {
		t.Errorf("header read %d bytes: %v", header.bytes, err)
	}
	for _, size := range []uint64{uint64(len(data)), 0} {
		input := &measuredPage{Reader: bytes.NewReader(data)}
		_, err := (DecodeOptions{Size: size}).DecodeAVIF(input, 80, 40, 1)
		if err == nil || input.bytes > MaxEncodedImageBytes+1 || (size > 0 && input.bytes != 0) {
			t.Errorf("size %d: read %d bytes: %v", size, input.bytes, err)
		}
	}
}
