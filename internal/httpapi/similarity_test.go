package httpapi

import (
	"archive/zip"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
)

func TestPageSimilarity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	db, err := catalog.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tags, err := catalog.OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer tags.Close()
	covers, err := reader.NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer covers.Close()
	root, second := t.TempDir(), t.TempDir()

	write := func(dir string, order []int) {
		f, err := os.Create(filepath.Join(dir, "test.cbz"))
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		// Store members in reverse order, with duplicate pages.
		for i := len(order) - 1; i >= 0; i-- {
			w, err := z.Create(strconv.Itoa(i+1) + ".jpg")
			if err != nil {
				t.Fatal(err)
			}
			// Render the same panels at different resolutions and JPEG qualities.
			scale := 4
			if dir == second {
				scale = 7
			}
			img := image.NewGray(image.Rect(0, 0, 16*scale, 16*scale))
			for j := range img.Pix {
				x, y := (j%img.Stride)/scale, (j/img.Stride)/scale
				if order[i] != 0 {
					img.Pix[j] = byte(31*order[i]*x + 37*y + 7*x*y)
				}
			}
			if err = jpeg.Encode(w, img, &jpeg.Options{Quality: 50 + 5*scale}); err != nil {
				t.Fatal(err)
			}
		}
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	// Enough pages to exercise concurrent preview windows under HTTP tracing.
	write(root, append([]int{1, 2, 1}, make([]int, 32)...))
	write(second, []int{4, 1, 0, 2, 1})
	lib, err := catalog.Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	a := lib.List()[0]
	other, err := lib.AddLibrary("Other", second, true)
	if err != nil {
		t.Fatal(err)
	}
	var b catalog.Book
	for _, book := range lib.List() {
		if book.LibraryID == other.ID {
			b = book
		}
	}
	if b.ID == "" {
		t.Fatal("missing second book")
	}
	defer obs.Start(io.Discard, "debug")()
	mux := obs.NewMux()
	registerSimilarity(mux, lib, tags, covers)
	request := func(id, query string, admin bool, want int) []byte {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/books/"+id+"/similarity?"+query, nil)
		u := access.User{Admin: admin, Permissions: map[string]bool{a.LibraryID: true}}
		res := httptest.NewRecorder()
		obs.HTTP(mux).ServeHTTP(res, req.WithContext(context.WithValue(req.Context(), scopeKey{}, u)))
		if res.Code != want {
			t.Fatalf("got %d: %s, want %d", res.Code, res.Body, want)
		}
		return res.Body.Bytes()
	}
	arg := "other=" + b.ID
	request(a.ID, arg, false, 404)
	request(b.ID, "other="+a.ID, false, 404)
	request(a.ID, "other=missing", true, 404)
	for _, q := range []string{"", "other=" + a.ID, arg + "&" + arg} {
		request(a.ID, q, true, 400)
	}
	var result catalog.PageComparison
	if err := json.Unmarshal(request(a.ID, arg, true, 200), &result); err != nil {
		t.Fatal(err)
	}
	if result.Matched != 3 || result.Left.Pages != 35 || result.Left.Comparable != 3 || result.Left.Coverage != 1 || result.Right.Pages != 5 || result.Right.Coverage != .75 || len(result.Matches) != 3 {
		t.Fatal(result)
	}
	if result.Right.Comparable != 4 || len(result.Right.Ignored) != 1 || result.Right.Ignored[0] != 3 || result.Similarity != 6.0/7 {
		t.Fatal(result)
	}
	for i, n := range []int{2, 4, 5} {
		pair := result.Matches[i]
		if pair.Page != i+1 || pair.OtherPage != n || pair.Similarity < .90 {
			t.Fatal(pair)
		}
	}
	if err := os.Truncate(b.Path, 1); err != nil {
		t.Fatal(err)
	}
	request(a.ID, arg, true, 409)
}
