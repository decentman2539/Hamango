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

func TestDeflateLiteralRuns(t *testing.T) {
	t.Run("dense", func(t *testing.T) { testLiteralRuns(t, 244) })
	t.Run("mixed", func(t *testing.T) { testLiteralRuns(t, 216) })
}

func testLiteralRuns(t *testing.T, alphabet byte) {
	// With a smaller alphabet more symbols get seven-bit codes.
	// Keep rare values and matches to interrupt runs at different offsets.
	data := make([]byte, 256<<10)
	rand.New(rand.NewSource(148)).Read(data)
	for i, b := range data {
		if i%16 != 0 {
			data[i] = b % alphabet
		}
		if i >= 4096 && i%1024 < 16 {
			data[i] = data[i-4096]
		}
	}
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}

	// Cross both minimum window sizes of the native fast loop.
	for _, chunk := range []int{15, 16, 257, 32768} {
		var parts []io.Reader
		for b := buf.Bytes(); len(b) > 0; {
			n := min(chunk, len(b))
			parts = append(parts, bytes.NewReader(b[:n]))
			b = b[n:]
		}
		r := inflatePage(io.MultiReader(parts...))
		var got bytes.Buffer
		var dst [4096]byte
		sizes := [...]int{259, 260, 261, len(dst)}
		for i := 0; ; i++ {
			n, err := r.Read(dst[:sizes[i%len(sizes)]])
			got.Write(dst[:n])
			if err == io.EOF {
				break
			}
			if err != nil || n == 0 {
				t.Fatalf("input chunk %d: read %d, %v", chunk, n, err)
			}
		}
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Bytes(), data) {
			t.Fatalf("literal run changed across %d-byte input boundaries", chunk)
		}
	}
	r := inflatePage(bytes.NewReader(buf.Bytes()[:buf.Len()-1]))
	defer r.Close()
	if _, err := io.Copy(io.Discard, r); err == nil {
		t.Fatal("accepted truncated literal stream")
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
