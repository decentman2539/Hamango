package catalog

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"mangagopher/internal/archive"
)

func TestCancelArchiveIdentityDuringShortRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	last := &cancelImportReader{cancel: cancel}
	var d archiveDigester
	first := io.LimitReader(rand.New(rand.NewSource(46)), 512<<10)
	got, err := d.identifyStream(ctx, io.MultiReader(first, last))
	if !errors.Is(err, context.Canceled) || last.reads != 1 || got != (archiveIDs{}) {
		t.Fatalf("reads %d, IDs %+v, err %v", last.reads, got, err)
	}
}

func TestSequentialArchiveIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book")
	data := make([]byte, 5<<20)
	rand.New(rand.NewSource(46)).Read(data)
	var d archiveDigester
	for _, n := range []int{0, 1025, 2048, 4097, 65536, 1<<20 - 1, 1 << 20, 1<<20 + 31, 4<<20 + 96, len(data), 100} {
		if err := os.WriteFile(path, data[:n], 0600); err != nil {
			t.Fatal(err)
		}
		want, err := archive.KOReaderDocumentID(path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := d.identify(context.Background(), path)
		if err != nil || got.documentID != want || got.digest != fmt.Sprintf("%x", sha256.Sum256(data[:n])) {
			t.Fatalf("size %d: %+v, %v", n, got, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.identify(ctx, path+".missing"); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation", err)
	}
}
