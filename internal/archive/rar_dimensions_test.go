package archive

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

type rarSizeEntry struct {
	name        string
	data        []byte
	independent bool
	badStream   bool
}

// RAR 4 stored blocks with the solid flags exercise sequential access
// without requiring the proprietary RAR compressor on developer machines.
func solidSizeFixture(t testing.TB, entries []rarSizeEntry) string {
	t.Helper()
	var data bytes.Buffer
	data.WriteString("Rar!\x1a\x07\x00")
	block := func(h []byte) {
		binary.LittleEndian.PutUint16(h[5:], uint16(len(h)))
		binary.LittleEndian.PutUint16(h, uint16(crc32.ChecksumIEEE(h[2:])))
		data.Write(h)
	}
	main := make([]byte, 13)
	main[2], main[3] = 0x73, 8
	block(main)
	for i, file := range entries {
		h := make([]byte, 32+len(file.name))
		h[2], h[4] = 0x74, 0x80
		if i > 0 && !file.independent {
			h[3] = 0x10
		}
		binary.LittleEndian.PutUint32(h[7:], uint32(len(file.data)))
		binary.LittleEndian.PutUint32(h[11:], uint32(len(file.data)))
		h[15], h[24], h[25] = 3, 20, 0x30
		if file.badStream {
			h[25] = 0x31 // malformed compressed payload
		}
		binary.LittleEndian.PutUint32(h[16:], crc32.ChecksumIEEE(file.data))
		binary.LittleEndian.PutUint16(h[26:], uint16(len(file.name)))
		binary.LittleEndian.PutUint32(h[28:], 0100644)
		copy(h[32:], file.name)
		block(h)
		data.Write(file.data)
	}
	block([]byte{0, 0, 0x7b, 0, 0, 0, 0})
	path := filepath.Join(t.TempDir(), "solid-pages.cbr")
	if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func rarSizeJPEG(t testing.TB, width int) []byte {
	t.Helper()
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewGray(image.Rect(0, 0, width, 30)), nil); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func TestSolidRARPageSizes(t *testing.T) {
	rotate := []byte{0xff, 0xd8, 0xff, 0xe1, 0, 34, 'E', 'x', 'i', 'f', 0, 0,
		'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 1, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
	long := func(width int) []byte {
		var data bytes.Buffer
		data.Write(rotate[:2])
		for i := 0; i < 2; i++ {
			data.Write([]byte{0xff, 0xe2, 0x9c, 0x42})
			data.Write(make([]byte, 40000))
		}
		data.Write(rotate[2:])
		data.Write(rarSizeJPEG(t, width)[2:])
		return data.Bytes()
	}
	path := solidSizeFixture(t, []rarSizeEntry{
		{name: "10.jpg", data: rarSizeJPEG(t, 10)},
		{name: "@eaDir/side.jpg", data: rarSizeJPEG(t, 11)},
		{name: "2.jpg", data: rarSizeJPEG(t, 20)},
		{name: "notes.txt", data: []byte("not a page")},
		{name: "5.jpg", data: long(50)},
		{name: "3.jpg", data: []byte("broken")},
		{name: "2.jpg", data: rarSizeJPEG(t, 21)},
		{name: "4.jpg", data: long(41)},
		{name: "1.jpg", data: append(rotate, rarSizeJPEG(t, 40)[2:]...)},
	})
	want := []PageSize{{30, 40}, {20, 30}, {21, 30}, {}, {30, 41}, {30, 50}, {10, 30}}
	got, err := PageSizes(context.Background(), path, len(want))
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("sizes %v, want %v: %v", got, want, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := PageSizes(ctx, path, len(want)); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled sizes: %v", err)
	}
	v, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	reader := v.SolidReader()
	defer reader.Close()
	if order := reader.PageOrder([]int{1, 2, 3, 5, 7}); !slices.Equal(order, []int{4, 1, 2, 3, 0}) {
		t.Fatalf("duplicate names interleaved with sidecars: %v", order)
	}
	if _, err := reader.Open(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled open", err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	var visited []int
	v.visitSizePages(ctx, path, nil, func(i int, _ io.Reader) {
		visited = append(visited, i)
		cancel()
	})
	if !slices.Equal(visited, []int{len(want) - 1}) {
		t.Fatalf("expected only the first physical entry before cancellation, got %v", visited)
	}
}

func TestSolidRARPageSizesBrokenStream(t *testing.T) {
	path := solidSizeFixture(t, []rarSizeEntry{
		{name: "1.jpg", data: rarSizeJPEG(t, 10)},
		{name: "2.jpg", data: []byte{0}, badStream: true},
		{name: "3.jpg", data: rarSizeJPEG(t, 20), independent: true},
		{name: "4.jpg", data: rarSizeJPEG(t, 40)},
	})
	want := []PageSize{{10, 30}, {}, {20, 30}, {}}
	v, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	seq := v.SolidReader()
	defer seq.Close()
	stream, err := seq.Open(context.Background(), 3)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(stream)
	stream.Close()
	if err != nil || !bytes.Equal(data, rarSizeJPEG(t, 20)) {
		t.Fatal("independent page after broken solid chain", err)
	}
	got, err := PageSizes(context.Background(), path, len(want))
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("sizes %v, want %v: %v", got, want, err)
	}
}

func BenchmarkSolidRARPageSizes(b *testing.B) {
	page := rarSizeJPEG(b, 40)
	entries := make([]rarSizeEntry, 64)
	for i := range entries {
		entries[i] = rarSizeEntry{name: strconv.Itoa(len(entries)-i) + ".jpg", data: page}
	}
	path := solidSizeFixture(b, entries)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sizes, err := PageSizes(context.Background(), path, len(entries))
		if err != nil || sizes[0] != (PageSize{40, 30}) || sizes[len(entries)-1] != sizes[0] {
			b.Fatalf("sizes %v: %v", sizes, err)
		}
	}
}

// RAR5 solid (-s -ds -m4), three 32px-tall JPEGs stored in reverse order.
// The first and last share three 48,000-byte JPEG comments. The last refers
// back beyond 256 KiB even though each individual file is smaller than that.
func TestSolidRARCrossFileDictionary(t *testing.T) {
	v, err := Open("testdata/solid.cbr")
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	stream := v.SolidReader()
	if stream == nil || len(v.Pages) != 3 {
		t.Fatal("expected three solid pages")
	}
	defer stream.Close()
	check := func(page int, r io.ReadCloser, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		// Read through EOF to check each stored checksum.
		data, err := io.ReadAll(r)
		if err != nil {
			t.Fatalf("page %d: %v", page, err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != 28-page || cfg.Height != 32 {
			t.Fatalf("page %d: %v, %v", page, cfg, err)
		}
	}
	for page := 3; page >= 1; page-- {
		r, err := stream.Open(context.Background(), page)
		check(page, r, err)
	}
	r, err := v.Pages[0].Open()
	check(1, r, err)
}

func BenchmarkSolidRARBody(b *testing.B) {
	page := rarSizeJPEG(b, 40)
	entries := make([]rarSizeEntry, 128)
	for i := range entries {
		entries[i] = rarSizeEntry{name: strconv.Itoa(len(entries)-i) + ".jpg", data: page}
	}
	v, err := Open(solidSizeFixture(b, entries))
	if err != nil {
		b.Fatal(err)
	}
	defer v.Close()
	pages := make([]int, len(entries))
	for i := range pages {
		pages[i] = i + 1
	}
	ctx := context.Background()
	for _, name := range []string{"replay", "ordered"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				var reader *SolidReader
				var order []int
				if name == "ordered" {
					reader = v.SolidReader()
					order = reader.PageOrder(pages)
				}
				for i := range pages {
					var r io.ReadCloser
					var err error
					if reader == nil {
						r, err = v.Pages[i].Open()
					} else {
						r, err = reader.Open(ctx, pages[order[i]])
					}
					if err != nil {
						b.Fatal(err)
					}
					n, err := io.Copy(io.Discard, r)
					r.Close()
					if err != nil || n != int64(len(page)) {
						b.Fatal(n, err)
					}
				}
				if reader != nil {
					reader.Close()
				}
			}
		})
	}
}

func TestSolidRARLightweightIdentitySkipsBuriedMetadata(t *testing.T) {
	// Put a >4 MiB payload before a solid ComicInfo.xml so lightweight analysis
	// counts pages and produces rar1: without unpacking the solid stream.
	big := append(rarSizeJPEG(t, 40), bytes.Repeat([]byte{0}, 5<<20)...)
	path := solidSizeFixture(t, []rarSizeEntry{
		{name: "01.jpg", data: big},
		{name: "02.jpg", data: rarSizeJPEG(t, 40)},
		{name: "ComicInfo.xml", data: []byte("<ComicInfo><Title>Buried</Title></ComicInfo>")},
	})
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	var readBytes int64
	obs := IOObserver(func(_ time.Duration, n int) { readBytes += int64(n) })
	a, digest, docID, err := obs.AnalyzeFastIdentity(context.Background(), path, info.Size())
	if err != nil {
		t.Fatal(err)
	}
	if a.Pages != 2 || !strings.HasPrefix(digest, "rar1:") || docID == "" {
		t.Fatalf("unexpected RAR analysis: pages=%d digest=%q doc=%q", a.Pages, digest, docID)
	}
	if readBytes <= 0 || readBytes > 256<<10 {
		t.Fatalf("solid RAR lightweight analysis read too many bytes: %d (file=%d)", readBytes, info.Size())
	}
}

func TestSolidRARExplicitMetadata(t *testing.T) {
	path := solidSizeFixture(t, []rarSizeEntry{
		{name: "01.jpg", data: append(rarSizeJPEG(t, 40), make([]byte, 5<<20)...)},
		{name: "ComicInfo.xml", data: []byte("<ComicInfo><Title>Original Title</Title><Writer>Author</Writer></ComicInfo>")},
	})
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	result, err := Analyze(path)
	if err != nil || result.MetadataError != nil || result.Metadata.Writer != "Author" {
		t.Fatalf("explicit analysis lost ComicInfo: %+v %v", result, err)
	}
	if err := os.Rename(path, path+".cbz"); err != nil {
		t.Fatal(err)
	}
	fast, digest, _, err := IOObserver(nil).AnalyzeFastIdentity(context.Background(), path+".cbz", info.Size())
	if err != nil || !fast.MetadataDeferred() || fast.Metadata.Writer != "" || !strings.HasPrefix(digest, "rar1:") {
		t.Fatal(fast, digest, err)
	}
	fast.CompleteMetadata()
	if fast.MetadataDeferred() || fast.MetadataError != nil || fast.Metadata != result.Metadata {
		t.Fatal("explicit analysis did not recover metadata", fast)
	}
}
