package reader

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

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
	first, err := store.Image("demo", path, "1", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Select("demo", 2, 2); err != nil {
		t.Fatal(err)
	}
	second, err := store.Image("demo", path, "1", 2)
	if err != nil || bytes.Equal(first, second) {
		t.Fatal("cover did not change", err)
	}
	shortened, err := store.Image("demo", path, "shortened", 1)
	if err != nil || !bytes.Equal(shortened, first) {
		t.Fatal("missing selected page should fall back to the first page", err)
	}
	second, err = store.Image("demo", path, "1", 2)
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
	cached, err := store.Image("demo", "missing", "1", 2)
	if err != nil || !bytes.Equal(cached, second) {
		t.Fatal("cache miss", err)
	}
	if _, err := store.Image("demo", "missing", "2", 2); err == nil {
		t.Fatal("stale image on new file version")
	}
}

func TestEPUBUsesDeclaredLegacyCover(t *testing.T) {
	data, err := renderCover("../archive/testdata/legacy-cover.epub", 1)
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
