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

	"hamango/internal/archive"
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
	b.memory.limit = 16 << 20
	_, err := b.renderImage(ctx, func() (io.ReadCloser, error) {
		return io.NopCloser(stream), nil
	}, archive.MaxScaledPagePixels, foreground, uint64(src.Len()), 0)
	if !errors.Is(err, context.Canceled) || stream.Len() < src.Len()/2 || b.memory.used != 0 {
		t.Fatalf("canceled decode: %v, unread %d/%d, reserved %d", err, stream.Len(), src.Len(), b.memory.used)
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
	}, archive.MaxScaledPagePixels, foreground, uint64(src.Len()), 0)
	if err != nil || opens != 1 {
		t.Fatalf("opened %d times: %v", opens, err)
	}
}

func TestPreviewWaitsForDecodeMemory(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 640, 320))
	var p, g bytes.Buffer
	if err := png.Encode(&p, img); err != nil {
		t.Fatal(err)
	}
	if err := gif.Encode(&g, img, nil); err != nil {
		t.Fatal(err)
	}
	samples := map[string][]byte{"png": p.Bytes(), "gif": g.Bytes()}
	if archive.CanEncodeWebP {
		data, err := archive.EncodeWebP(img)
		if err != nil {
			t.Fatal(err)
		}
		samples["webp"] = data
	}
	for name, data := range samples {
		t.Run(name, func(t *testing.T) {
			b := newRenderBudget(32)
			b.memory.limit = 8 << 20
			open := func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }
			if err := b.acquireDecode(context.Background(), foreground, b.memory.limit); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
			defer cancel()
			_, err := b.renderImage(ctx, open, archive.MaxThumbnailPixels, foreground, uint64(len(data)), 0)
			b.releaseDecode(b.memory.limit)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("preview bypassed exhausted budget: %v", err)
			}
			result, err := b.renderImage(context.Background(), open, archive.MaxThumbnailPixels, foreground, uint64(len(data)), 0)
			if err != nil || len(result) == 0 || b.memory.used != 0 {
				t.Fatalf("preview after cancellation: %v, %d bytes held", err, b.memory.used)
			}
		})
	}
}

func TestSmallPreviewsCannotStarveReadingMemory(t *testing.T) {
	var p bytes.Buffer
	if err := png.Encode(&p, image.NewGray(image.Rect(0, 0, 640, 320))); err != nil {
		t.Fatal(err)
	}
	open := func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(p.Bytes())), nil }
	b := newRenderBudget(32)
	b.memory.limit = 32 << 20
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// A page needs more than the remaining 16 MiB. Later small requests
	// must let the free space accumulate until the page can start.
	if err := b.acquireDecode(ctx, foreground, 16<<20); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := b.renderImage(ctx, open, archive.MaxThumbnailPixels, readingPage, uint64(p.Len()), 0)
		done <- err
	}()
	for {
		b.mu.Lock()
		waiting := b.memory.readers.Len() > 0
		b.mu.Unlock()
		if waiting {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("page never queued")
		}
		time.Sleep(time.Millisecond)
	}
	short, stop := context.WithTimeout(ctx, 40*time.Millisecond)
	defer stop()
	_, err := b.renderImage(short, open, archive.MaxThumbnailPixels, foreground, uint64(p.Len()), 0)
	b.releaseDecode(16 << 20)
	if pageErr := <-done; pageErr != nil {
		t.Fatal(pageErr)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a smaller preview bypassed the waiting page: %v", err)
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
	defer covers.Close()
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
					data, _, err = covers.Preview(ctx, path, i-1, "")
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

func TestSpreadFirstPageOnlyCropsGeneratedCover(t *testing.T) {
	ctx := context.Background()
	store := testCovers(t)
	img := image.NewRGBA(image.Rect(0, 0, 1280, 960))
	for y := range 960 {
		for x := range 1280 {
			c := color.RGBA{R: 255, A: 255}
			if x >= 640 {
				c = color.RGBA{B: 255, A: 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	var raw, book bytes.Buffer
	if err := png.Encode(&raw, img); err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(&book)
	for _, name := range []string{"1.png", "2.png"} {
		entry, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(raw.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "spread.cbz")
	if err := os.WriteFile(path, book.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(cropped bool, data []byte, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		got, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		r, _, b, _ := got.At(300, 120).RGBA()
		if cropped {
			if got.Bounds() != image.Rect(0, 0, 320, 480) || r <= b {
				t.Errorf("want left panel at cover resolution, got %v red=%d blue=%d", got.Bounds(), r, b)
			}
		} else if got.Bounds() != image.Rect(0, 0, 320, 240) || r >= b {
			t.Errorf("lost right panel of full spread: %v red=%d blue=%d", got.Bounds(), r, b)
		}
	}
	preview, _, err := store.Preview(ctx, path, 1, "preview")
	check(false, preview, err)
	if _, err := store.cache.Exec("INSERT INTO cover_state(book_id,page,version,thumbnail) VALUES('book',1,'cover-4:v1',?); INSERT INTO cover_images VALUES('book',0,?)", len(preview), preview); err != nil {
		t.Fatal(err)
	}
	cover, err := store.Image(ctx, "book", path, "v1", 2)
	check(true, cover, err)
	first, err := store.FirstPreview(ctx, "book", path, "v1")
	check(false, first, err)
	hit, err := store.Image(ctx, "book", "missing.cbz", "v1", 2)
	check(true, hit, err)
	// A cover created before first_preview existed could be a cropped spread.
	if _, err := store.db.Exec("CREATE TABLE shelf(id TEXT PRIMARY KEY); INSERT INTO shelf VALUES('book')"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.cache.Exec("UPDATE cover_state SET first_preview=NULL,card=0; DELETE FROM cover_images WHERE kind=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WarmCover(ctx, "book", path, "v1", 2); err != nil {
		t.Fatal(err)
	}
	first, err = store.FirstPreview(ctx, "book", "missing.cbz", "v1")
	check(false, first, err)
	if found, err := store.FirstPreview(ctx, "book", path, "v2"); err != nil || found != nil {
		t.Fatal("outdated first page", err)
	}
	if err := store.Select("book", 2, 2); err != nil {
		t.Fatal(err)
	}
	selected, err := store.Image(ctx, "book", path, "v1", 2)
	check(false, selected, err)
	if first, err := store.FirstPreview(ctx, "book", path, "v1"); err != nil || first != nil {
		t.Fatal("selected cover is not a first page preview", err)
	}
	uploaded, err := store.UploadThumbnail(ctx, raw.Bytes())
	check(false, uploaded, err)
}

func TestCardBackfillFromStoredCover(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	img := image.NewGray(image.Rect(0, 0, 320, 480))
	rand.New(rand.NewSource(1)).Read(img.Pix)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE covers(book_id TEXT PRIMARY KEY, page INTEGER NOT NULL DEFAULT 1, version TEXT NOT NULL DEFAULT '', thumbnail BLOB) WITHOUT ROWID;
 INSERT INTO covers VALUES('book',2,?,?)`, coverVersion("missing.cbz", "v"), buf.Bytes()); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store, err := NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.WarmCover(ctx, "book", "missing.cbz", "v", 2); err != nil {
		t.Fatal(err)
	}
	var card []byte
	if err := store.cache.QueryRow("SELECT data FROM cover_images WHERE book_id='book' AND kind=1").Scan(&card); err != nil || len(card) == 0 || len(card) >= buf.Len() {
		t.Fatal("card was not persisted from existing JPEG", len(card), err)
	}
	if _, err := store.cache.Exec("CREATE TRIGGER prevent_rewrite BEFORE UPDATE ON cover_state BEGIN SELECT RAISE(ABORT,'unexpected rewrite'); END"); err != nil {
		t.Fatal(err)
	}
	store, err = NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if hit, err := store.WarmCover(ctx, "book", "missing.cbz", "v", 2); err != nil || !hit {
		t.Fatal("restart should find the stored card", err)
	}
	if read, err := store.BookCard(ctx, "book", "missing.cbz", "v", 2); err != nil || !bytes.Equal(read, card) {
		t.Fatal("stored card changed on read", err)
	}
	if _, err := store.cache.Exec("DROP TRIGGER prevent_rewrite"); err != nil {
		t.Fatal(err)
	}
	if err := store.Select("book", 1, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BookCard(ctx, "book", "missing.cbz", "v", 2); err == nil {
		t.Fatal("stale card after selection")
	}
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
	defer store.Close()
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
	preview, _, err := store.Preview(context.Background(), path, 1, "v1")
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if hit, _, err := reopened.Preview(context.Background(), "missing", 1, "v1"); err != nil || !bytes.Equal(hit, preview) {
		t.Fatal("preview not reused", err)
	}
	if _, _, err := reopened.Preview(context.Background(), "missing", 1, "v2"); err == nil {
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
	data, err := newRenderBudget(1).renderThumbnail(context.Background(), "../archive/testdata/legacy-cover.epub", 1, foreground, nil)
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
		data, err := newRenderBudget(1).renderThumbnail(context.Background(), "testdata/jpeg-orientation.cbz", index+1, foreground, nil)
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
	data, err := newRenderBudget(1).renderThumbnail(context.Background(), path, 1, foreground, nil)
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
	defer store.Close()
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
	defer covers.Close()
	covers.budget = newRenderBudget(0)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := covers.Preview(ctx, "missing.cbz", 1, "")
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
	data, err := newRenderBudget(1).renderThumbnail(context.Background(), "testdata/jpeg-xmp-orientation.cbz", 1, foreground, nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := newRenderBudget(1).renderThumbnail(context.Background(), "testdata/jpeg-orientation.cbz", 6, foreground, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, want) {
		t.Fatal("adding XMP changed the displayed cover")
	}
}

func TestRARWindowAndPixelsShareBudget(t *testing.T) {
	const path = "../archive/testdata/colors.cbr"
	b := newRenderBudget(32)
	b.memory.limit = 2 << 20
	// Less space remains than even the smallest RAR dictionary.
	const other = (2 << 20) - (128 << 10)
	b.memory.used = other
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := b.renderThumbnail(ctx, path, 2, foreground, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CBR skipped the archive window: %v", err)
	}
	if b.memory.used != other {
		t.Fatalf("canceled CBR retained memory: %d", b.memory.used)
	}
	b.releaseDecode(other)
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if data, err := b.renderThumbnail(ctx, path, 2, foreground, nil); err != nil || len(data) == 0 || b.memory.used != 0 {
		t.Fatalf("CBR after release: %v, held %d", err, b.memory.used)
	}
}

func BenchmarkCBRCover(b *testing.B) {
	budget := newRenderBudget(1)
	for range b.N {
		data, err := budget.renderThumbnail(context.Background(), "../archive/testdata/colors.cbr", 2, foreground, nil)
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
	defer store.Close()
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
	defer reopened.Close()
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
