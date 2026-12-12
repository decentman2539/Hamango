package reader

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"mangagopher/internal/archive"
)

type cancelPageStream struct {
	*bytes.Reader
	cancel context.CancelFunc
}

func (s cancelPageStream) Read(p []byte) (int, error) {
	n, err := s.Reader.Read(p)
	if s.Reader.Size()-int64(s.Len()) >= 64<<10 {
		s.cancel()
	}
	return n, err
}

func TestCancelMidDecode(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 1024, 1024))
	rand.New(rand.NewSource(1)).Read(img.Pix)
	var src bytes.Buffer
	if err := jpeg.Encode(&src, img, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := cancelPageStream{bytes.NewReader(src.Bytes()), cancel}
	b := newRenderBudget(1)
	b.decodeBytes = 16 << 20
	_, err := b.renderImage(ctx, func() (io.ReadCloser, error) {
		return io.NopCloser(stream), nil
	}, archive.MaxPageJPEGPixels, foreground, uint64(src.Len()))
	if !errors.Is(err, context.Canceled) || stream.Len() < src.Len()/2 || b.decodeUsed != 0 {
		t.Fatalf("canceled decode: %v, unread %d/%d, reserved %d", err, stream.Len(), src.Len(), b.decodeUsed)
	}
}

func TestJPEGThumbnailSingleStream(t *testing.T) {
	var src bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 800, 600))
	if err := jpeg.Encode(&src, img, nil); err != nil {
		t.Fatal(err)
	}
	opens := 0
	_, err := newRenderBudget(1).renderImage(context.Background(), func() (io.ReadCloser, error) {
		opens++
		return io.NopCloser(bytes.NewReader(src.Bytes())), nil
	}, archive.MaxPageJPEGPixels, foreground, uint64(src.Len()))
	if err != nil || opens != 1 {
		t.Fatalf("opened %d times: %v", opens, err)
	}
}

func TestCoverUsesGIFFrameDimensions(t *testing.T) {
	palette := color.Palette{color.White, color.Black}
	frame := image.NewPaletted(image.Rect(5, 20, 105, 70), palette)
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &gif.GIF{
		Image: []*image.Paletted{frame}, Delay: []int{0},
		Config: image.Config{ColorModel: palette, Width: 800, Height: 800},
	}); err != nil {
		t.Fatal(err)
	}
	data, err := testCovers(t).UploadThumbnail(context.Background(), buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 100 || cfg.Height != 50 {
		t.Fatalf("expected original first frame, got %dx%d: %v", cfg.Width, cfg.Height, err)
	}
}

func TestAVIFConcurrentPreviews(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	covers, err := NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	const path = "testdata/colors-avif.cbz"
	ctx := context.Background()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range 3 {
				var data []byte
				var err error
				switch i {
				case 0:
					sizes, err := archive.PageSizes(ctx, path, 2)
					if err != nil || len(sizes) != 2 || sizes[1].Width != 512 || sizes[0].Height != 320 {
						t.Errorf("AVIF sizes: %v, %v", sizes, err)
					}
					continue
				case 1:
					data, err = covers.Image(ctx, "cover", path, "v1", 2)
				default:
					data, err = covers.Preview(ctx, path, i-1, "")
				}
				if err != nil {
					t.Error(err)
					return
				}
				img, err := jpeg.Decode(bytes.NewReader(data))
				if err != nil {
					t.Error(err)
					return
				}
				r, _, b, _ := img.At(100, 100).RGBA()
				if (i == 3 && b <= r) || (i != 3 && r <= b) {
					t.Errorf("AVIF pixels mixed up for request %d: red=%d blue=%d", i, r, b)
				}
			}
		}()
	}
	close(start)
	wg.Wait()
}

func TestCoverSelectionAndCache(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	store, err := NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "book.cbz")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(file)
	for i, c := range []color.RGBA{{R: 255, A: 255}, {B: 255, A: 255}} {
		img := image.NewRGBA(image.Rect(0, 0, 640, 960))
		for y := 0; y < 960; y++ {
			for x := 0; x < 640; x++ {
				img.SetRGBA(x, y, c)
			}
		}
		w, err := z.Create([]string{"1.png", "2.png"}[i])
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(w, img); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	preview, err := store.Preview(context.Background(), path, 1, "v1")
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	if hit, err := reopened.Preview(context.Background(), "missing", 1, "v1"); err != nil || !bytes.Equal(hit, preview) {
		t.Fatal("preview not reused", err)
	}
	if _, err := reopened.Preview(context.Background(), "missing", 1, "v2"); err == nil {
		t.Fatal("stale preview")
	}
	first, err := store.Image(context.Background(), "demo", path, "1", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Select("demo", 2, 2); err != nil {
		t.Fatal(err)
	}
	second, err := store.Image(context.Background(), "demo", path, "1", 2)
	if err != nil || bytes.Equal(first, second) {
		t.Fatal("cover did not change", err)
	}
	shortened, err := store.Image(context.Background(), "demo", path, "shortened", 1)
	if err != nil || !bytes.Equal(shortened, first) {
		t.Fatal("missing selected page should fall back to the first page", err)
	}
	second, err = store.Image(context.Background(), "demo", path, "1", 2)
	if err != nil || bytes.Equal(second, first) {
		t.Fatal("restored page should use the original selection", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(second))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 320 || img.Bounds().Dy() != 480 {
		t.Fatal(img.Bounds())
	}
	r, _, b, _ := img.At(0, 0).RGBA()
	if b <= r {
		t.Fatal("expected blue second page")
	}
	if err := store.Select("demo", 2, 2); err != nil {
		t.Fatal(err)
	}
	cached, err := store.Image(context.Background(), "demo", "missing", "1", 2)
	if err != nil || !bytes.Equal(cached, second) {
		t.Fatal("cache miss", err)
	}
	if _, err := store.Image(context.Background(), "demo", "missing", "2", 2); err == nil {
		t.Fatal("stale image on new file version")
	}
}

func TestEPUBUsesDeclaredLegacyCover(t *testing.T) {
	data, err := newRenderBudget(1).renderCover(context.Background(), "../archive/testdata/legacy-cover.epub", 1, foreground)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	r, _, b, _ := img.At(0, 0).RGBA()
	if b < 2*r {
		t.Fatalf("expected blue publisher cover, got red=%d blue=%d", r, b)
	}
}

func TestJPEGCoverOrientation(t *testing.T) {
	for index, corners := range []string{"0123", "1032", "3210", "2301", "0213", "2031", "3120", "1302"} {
		data, err := newRenderBudget(1).renderCover(context.Background(), "testdata/jpeg-orientation.cbz", index+1, foreground)
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		width, height := 80, 40
		if index >= 4 {
			width, height = height, width
		}
		if img.Bounds() != image.Rect(0, 0, width, height) {
			t.Fatalf("orientation %d: %v", index+1, img.Bounds())
		}
		for i, want := range corners {
			r, _, _, _ := img.At((2*(i%2)+1)*width/4, (2*(i/2)+1)*height/4).RGBA()
			delta := int(r>>8) - (30 + 60*int(want-'0'))
			if delta < -4 || delta > 4 {
				t.Fatalf("orientation %d corner %d: %d", index+1, i, r>>8)
			}
		}
	}
}

func TestCoverPreservesFineScreenTone(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 640, 960))
	for y := 0; y < 960; y++ {
		for x := 0; x < 640; x++ {
			img.SetGray(x, y, color.Gray{Y: uint8((x + y) % 2 * 255)})
		}
	}
	var book bytes.Buffer
	z := zip.NewWriter(&book)
	w, err := z.Create("1.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(w, img); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tone.cbz")
	if err := os.WriteFile(path, book.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := newRenderBudget(1).renderCover(context.Background(), path, 1, foreground)
	if err != nil {
		t.Fatal(err)
	}
	cover, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if cover.Bounds() != image.Rect(0, 0, 320, 480) {
		t.Fatal(cover.Bounds())
	}
	for y := 4; y < 480; y += 8 {
		for x := 4; x < 320; x += 8 {
			r, _, _, _ := cover.At(x, y).RGBA()
			if r>>8 < 125 || r>>8 > 130 {
				t.Fatalf("screen tone at (%d,%d) = %d, want mid-gray", x, y, r>>8)
			}
		}
	}
}

func TestCachedCoverAvailableWhileGenerating(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	store, err := NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	path := "testdata/jpeg-orientation.cbz"
	want, err := store.Image(context.Background(), "cached", path, "v1", 8)
	if err != nil {
		t.Fatal(err)
	}

	store.budget = newRenderBudget(0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		got, err := store.Image(ctx, "cached", "missing.cbz", "v1", 8)
		if err == nil && !bytes.Equal(got, want) {
			err = errors.New("cached thumbnail changed")
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cached cover waited for image generation")
	}
}

func TestCanceledPreviewLeavesBusyQueue(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	covers, err := NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	covers.budget = newRenderBudget(0)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := covers.Preview(ctx, "missing.cbz", 1, "")
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled preview still waiting")
	}
}

func TestJPEGCoverWithXMPBeforeEXIF(t *testing.T) {
	data, err := newRenderBudget(1).renderCover(context.Background(), "testdata/jpeg-xmp-orientation.cbz", 1, foreground)
	if err != nil {
		t.Fatal(err)
	}
	want, err := newRenderBudget(1).renderCover(context.Background(), "testdata/jpeg-orientation.cbz", 6, foreground)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, want) {
		t.Fatal("adding XMP changed the displayed cover")
	}
}

func BenchmarkCBRCover(b *testing.B) {
	budget := newRenderBudget(1)
	for range b.N {
		data, err := budget.renderCover(context.Background(), "../archive/testdata/colors.cbr", 2, foreground)
		if err != nil || len(data) == 0 {
			b.Fatal(err)
		}
	}
}

func TestUploadedCoverSurvivesVersionAndPageSelection(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 640, 960))); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.Upload(ctx, "book", picture.Bytes()); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	data, err := reopened.Image(ctx, "book", "missing.cbz", "new-version", 3)
	if err != nil {
		t.Fatal(err)
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width != 320 || config.Height != 480 {
		t.Fatalf("thumbnail: %v, %v", config, err)
	}
	if err := reopened.Upload(ctx, "book", []byte("invalid")); err == nil {
		t.Fatal("accepted invalid image")
	}
	stored, err := reopened.Image(ctx, "book", "missing.cbz", "new-version", 3)
	if err != nil || !bytes.Equal(stored, data) {
		t.Fatal("invalid upload replaced original cover")
	}
	if err := reopened.Select("book", 1, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Image(ctx, "book", "missing.cbz", "new-version", 3); err == nil {
		t.Fatal("uploaded cover still selected")
	}
}
