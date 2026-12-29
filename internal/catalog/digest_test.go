package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"

	"hamango/internal/archive"
)

type digestReader struct {
	io.Reader
	reads, largest int
}

func (r *digestReader) Read(p []byte) (int, error) {
	r.reads++
	r.largest = max(r.largest, len(p))
	return r.Reader.Read(p)
}

func TestArchiveIdentityReadBudget(t *testing.T) {
	// The final read observes EOF. Small volumes fit in one request, and
	// the hint must not add a probe read in front of a large volume.
	for _, tc := range []struct{ size, reads int }{
		{0, 1}, {512, 2}, {64 << 10, 2}, {(512 << 10) - 1, 2}, {512 << 10, 2}, {(512 << 10) + 1, 3}, {5 << 20, 11},
	} {
		n := tc.size
		r := &digestReader{Reader: bytes.NewReader(make([]byte, n))}
		var d archiveDigester
		if _, err := d.identifyStream(context.Background(), r, int64(n)); err != nil {
			t.Fatal(err)
		}
		if n == 512 && r.largest > 64<<10 {
			t.Errorf("tiny archive requested a %d-byte read", r.largest)
		}
		if r.reads != tc.reads {
			t.Errorf("size %d: got %d reads, want %d including EOF", n, r.reads, tc.reads)
		}
	}
}

func TestCancelArchiveIdentityDuringShortRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	last := &cancelImportReader{cancel: cancel}
	var d archiveDigester
	first := io.LimitReader(rand.New(rand.NewSource(46)), 512<<10)
	got, err := d.identifyStream(ctx, io.MultiReader(first, last), 1<<20)
	if !errors.Is(err, context.Canceled) || last.reads != 1 || got != (archiveIDs{}) {
		t.Fatalf("reads %d, IDs %+v, err %v", last.reads, got, err)
	}
}

func TestArchiveIdentityChangedLengthAndReadError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book")
	data := make([]byte, (1<<20)+17)
	rand.New(rand.NewSource(155)).Read(data)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	want, err := archive.KOReaderDocumentID(path)
	if err != nil {
		t.Fatal(err)
	}
	var d archiveDigester
	for _, hint := range []int64{1, 16 << 20} {
		src := iotest.HalfReader(bytes.NewReader(data))
		got, err := d.identifyStream(context.Background(), src, hint)
		if err != nil || got.documentID != want || got.digest != fmt.Sprintf("%x", sha256.Sum256(data)) {
			t.Fatalf("short reads, hint %d: %+v, %v", hint, got, err)
		}
	}
	broken := errors.New("read failed")
	for _, n := range []int{1, (512 << 10) + 9} {
		r := io.MultiReader(bytes.NewReader(data[:n]), iotest.ErrReader(broken))
		if got, err := d.identifyStream(context.Background(), r, 1<<20); !errors.Is(err, broken) || got != (archiveIDs{}) {
			t.Fatalf("size %d: leaked partial identity: %+v, %v", n, got, err)
		}
	}
}

func BenchmarkArchiveIdentity(b *testing.B) {
	for _, n := range []int{512, 32 << 10, 256 << 10, (512 << 10) - 1, 512 << 10, 2 << 20, 64 << 20} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "book")
			if err := os.WriteFile(path, make([]byte, n), 0600); err != nil {
				b.Fatal(err)
			}
			for _, mode := range []string{"fresh", "reused"} {
				b.Run(mode, func(b *testing.B) {
					var d archiveDigester
					if mode == "reused" {
						if _, err := d.identify(context.Background(), path, int64(n)); err != nil {
							b.Fatal(err)
						}
					}
					b.ReportAllocs()
					b.SetBytes(int64(n))
					b.ResetTimer()
					for range b.N {
						if mode == "fresh" {
							d = archiveDigester{}
						}
						if _, err := d.identify(context.Background(), path, int64(n)); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}

func TestSequentialArchiveIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book")
	data := make([]byte, 5<<20)
	rand.New(rand.NewSource(46)).Read(data)
	var d archiveDigester
	for _, n := range []int{0, 1025, 2048, 4097, 65536, 512<<10 - 1, 512 << 10, 512<<10 + 1, 1<<20 - 1, 1 << 20, 1<<20 + 31, 4<<20 + 96, len(data), 100} {
		if err := os.WriteFile(path, data[:n], 0600); err != nil {
			t.Fatal(err)
		}
		want, err := archive.KOReaderDocumentID(path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := d.identify(context.Background(), path, int64(n))
		if err != nil || got.documentID != want || got.digest != fmt.Sprintf("%x", sha256.Sum256(data[:n])) {
			t.Fatalf("size %d: %+v, %v", n, got, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.identify(ctx, path+".missing", 0); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation", err)
	}
}
