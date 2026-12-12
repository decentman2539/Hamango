//go:build nativeimages

package archive

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/png"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
)

func TestInflatePage(t *testing.T) {
	noise := make([]byte, 128<<10)
	rand.New(rand.NewSource(1)).Read(noise)
	for _, content := range [][]byte{nil, noise, bytes.Repeat([]byte("hello"), 1<<16)} {
		var encoded bytes.Buffer
		w, err := flate.NewWriter(&encoded, flate.DefaultCompression)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		for _, src := range []io.Reader{bytes.NewReader(encoded.Bytes()), iotest.DataErrReader(bytes.NewReader(encoded.Bytes())), iotest.HalfReader(bytes.NewReader(encoded.Bytes()))} {
			r := inflatePage(src)
			if err := iotest.TestReader(r, content); err != nil {
				t.Fatal(err)
			}
			if r.Close() != nil || r.Close() != nil {
				t.Fatal("close failed")
			}
		}
		r := inflatePage(bytes.NewReader(encoded.Bytes()[:encoded.Len()-1]))
		if _, err := io.Copy(io.Discard, r); err == nil {
			t.Fatal("accepted truncated stream")
		}
		r.Close()
	}
}

func TestDeflatedPageCRC(t *testing.T) {
	var raw bytes.Buffer
	z := zip.NewWriter(&raw)
	w, err := z.Create("1.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(w, image.NewRGBA(image.Rect(0, 0, 15, 12))); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	pos := bytes.Index(raw.Bytes(), []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint32(raw.Bytes()[pos+16:], 12345)
	path := filepath.Join(t.TempDir(), "page.zip")
	if err := os.WriteFile(path, raw.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	r, _, err := OpenPage(context.Background(), path, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err = io.Copy(io.Discard, r); !errors.Is(err, zip.ErrChecksum) {
		t.Fatal(err)
	}
	for range 2 {
		sizes, err := PageSizes(context.Background(), path, 1)
		if err != nil || len(sizes) != 1 || sizes[0] != (PageSize{}) {
			t.Fatal("bad checksum accepted", sizes, err)
		}
		v, err := OpenForReading(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		cached := v.dimensions != nil && v.dimensions.pages != nil
		v.Close()
		if cached {
			t.Fatal("cached dimensions after a checksum error")
		}
	}
}
