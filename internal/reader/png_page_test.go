package reader

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"io"
	"testing"
	"time"

	"mangagopher/internal/archive"
)

func TestPNGPageReserveBeforeOpen(t *testing.T) {
	blocked := errors.New("no memory available")
	_, err := convertPNG(func() (io.ReadCloser, error) {
		t.Fatal("opened renderer while out of memory")
		return nil, nil
	}, archive.DecodeOptions{Context: context.Background(), Reserve: func(int64) error { return blocked }})
	if !errors.Is(err, blocked) {
		t.Fatal(err)
	}
}

func TestPNGPageCanceledHeader(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := convertPNG(func() (io.ReadCloser, error) {
		cancel()
		return io.NopCloser(bytes.NewReader(nil)), nil
	}, archive.DecodeOptions{Context: ctx})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("other readers would inherit the conversion failure: %v", err)
	}
}

func TestPNGPageOpenFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failure := errors.New("render process stopped")
	_, err := convertPNG(func() (io.ReadCloser, error) {
		cancel()
		return nil, failure
	}, archive.DecodeOptions{Context: ctx})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected cancellation error: %v", err)
	}
	_, err = convertPNG(func() (io.ReadCloser, error) {
		return nil, failure
	}, archive.DecodeOptions{Context: context.Background()})
	if !errors.Is(err, failure) || errors.Is(err, ErrPageConversion) {
		t.Fatalf("wrong classification for renderer error: %v", err)
	}
}

func TestPNGPageAdmission(t *testing.T) {
	c := testCovers(t)
	const path = "testdata/jpeg-orientation.cbz"
	for _, block := range []string{"cpu", "memory"} {
		c.budget = newRenderBudget(1)
		if block == "cpu" {
			c.budget.cpu.limit = 0
		} else {
			c.budget.memory.limit = 16 << 20
			c.budget.memory.used = c.budget.memory.limit
		}
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		_, err := c.PNGPage(ctx, path, 1, "v1")
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || c.budget.pending != 0 {
			t.Fatalf("did not wait for %s: %v", block, err)
		}
	}
	c.budget = newRenderBudget(1)
	for _, path := range []string{path, "testdata/colors-avif.cbz", "../archive/testdata/colors.cbr"} {
		r, err := c.PNGPage(context.Background(), path, 1, "v2")
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = png.Decode(bytes.NewReader(got)); err != nil {
			t.Fatal(path, err)
		}
		src, kind, err := archive.OpenPage(context.Background(), path, 1)
		if err != nil {
			t.Fatal(err)
		}
		if kind == "image/png" {
			original, err := io.ReadAll(src)
			if err != nil || !bytes.Equal(original, got) {
				t.Fatal("PNG was re-encoded")
			}
		}
		src.Close()
	}
}
