package reader

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// colors.cbr contains two stored RAR4 pages, in reverse reading order.
// Set the archive and entry flags so rardecode requires a sequential reader.
func solidBook(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../archive/testdata/colors.cbr")
	if err != nil {
		t.Fatal(err)
	}
	for p := raw[7:]; len(p) >= 7; {
		h := p[:binary.LittleEndian.Uint16(p[5:])]
		size := len(h)
		switch h[2] {
		case 0x73:
			h[3] |= 8
		case 0x74:
			h[3] |= 0x10
			size += int(binary.LittleEndian.Uint32(h[7:]))
		}
		binary.LittleEndian.PutUint16(h, uint16(crc32.ChecksumIEEE(h[2:])))
		p = p[size:]
	}
	path := filepath.Join(t.TempDir(), "solid.cbr")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSolidRARIndexWindow(t *testing.T) {
	c := testCovers(t)
	path := solidBook(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	b := c.budget
	b.memory.limit = 96 << 20
	w := c.IndexPreviews("book", path, "v", "")
	defer w.Close()
	second, err := w.Page(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	// Only a stream that is already open can still serve the next page.
	if err := os.Rename(path, path+".moved"); err != nil {
		t.Fatal(err)
	}
	first, err := w.Page(ctx, 1)
	if err != nil || len(first) == 0 || bytes.Equal(first, second) {
		t.Fatal("lost sequential source", err)
	}
	if b.memory.used != 64<<20 || b.cpu.used != 0 {
		t.Fatal("only the dictionary should remain reserved", b.memory.used, b.cpu.used)
	}
	if err := os.Rename(path+".moved", path); err != nil {
		t.Fatal(err)
	}
	if err := b.acquireDecode(ctx, readingPage, b.memory.limit); err != nil {
		t.Fatal("idle dictionary blocked reading", err)
	}
	b.releaseDecode(b.memory.limit)
	if data, err := w.Page(ctx, 2); err != nil || !bytes.Equal(data, second) {
		t.Fatal("lost page after reclaim", err)
	}
	w.Close()
	if b.memory.used != 0 {
		t.Fatal("leaked reservation", b.memory.used)
	}
}
