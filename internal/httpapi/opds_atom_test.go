package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
	"hamango/internal/reader"
)

type parsedLink struct {
	Rel   string `xml:"rel,attr"`
	Href  string `xml:"href,attr"`
	Type  string `xml:"type,attr"`
	Count int    `xml:"http://vaemendis.net/opds-pse/ns count,attr"`
}
type parsedFeed struct {
	XMLName xml.Name     `xml:"http://www.w3.org/2005/Atom feed"`
	Links   []parsedLink `xml:"link"`
	Entries []struct {
		Title string       `xml:"title"`
		Links []parsedLink `xml:"link"`
	} `xml:"entry"`
}

func TestOPDSAtomReader(t *testing.T) {
	root := t.TempDir()
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	for i := 1; i <= 2; i++ {
		f, err := z.Create(fmt.Sprintf("%d.jpg", i))
		if err != nil {
			t.Fatal(err)
		}
		if err = jpeg.Encode(f, image.NewGray(image.Rect(0, 0, 8*i, 12)), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 25; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("Sea & 星 %02d.cbz", i)), data.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "catalog.sqlite")
	tags, err := catalog.OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer tags.Close()
	db, err := catalog.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := catalog.Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	const email = "reader@example.test"
	if err = accounts.Create(email, "reader-password", false); err != nil {
		t.Fatal(err)
	}
	key, err := accounts.CreateKey(1, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err = accounts.SetDownload(1, false); err != nil {
		t.Fatal(err)
	}
	progress, err := reader.New(db)
	if err != nil {
		t.Fatal(err)
	}
	covers, err := reader.NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer covers.Close()
	app := Handler(lib, tags, accounts, progress, nil, nil, nil, covers)
	get := func(href string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", href, nil)
		r.SetBasicAuth(email, key.Secret)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: got %d, want %d", href, w.Code, status)
		}
		return w
	}
	feed := func(href string) parsedFeed {
		t.Helper()
		w := get(href, 200)
		var f parsedFeed
		if err := xml.Unmarshal(w.Body.Bytes(), &f); err != nil || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/atom+xml") {
			t.Fatalf("feed %s: %v %s", href, err, w.Header().Get("Content-Type"))
		}
		return f
	}
	find := func(links []parsedLink, rel string) parsedLink {
		t.Helper()
		for _, link := range links {
			if link.Rel == rel {
				return link
			}
		}
		t.Fatalf("missing %s: %+v", rel, links)
		return parsedLink{}
	}
	const start = "/opds/v1.2/catalog"
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest("GET", start, nil))
	if w.Code != 401 || !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Basic ") {
		t.Errorf("no Basic challenge: %d", w.Code)
	}
	catalogFeed := feed(start)
	libID := lib.List()[0].LibraryID
	library := "/opds/v1.2/libraries/" + libID
	seen := false
	for _, entry := range catalogFeed.Entries {
		if find(entry.Links, "subsection").Href == library {
			seen = true
		}
	}
	if !seen {
		t.Fatal("library missing from catalog")
	}
	books := feed(library)
	if len(books.Entries) != 24 || !strings.Contains(books.Entries[0].Title, "Sea & 星") {
		t.Fatal("wrong first page")
	}
	if len(feed(find(books.Links, "next").Href).Entries) != 1 {
		t.Fatal("missing second page")
	}
	var desc struct {
		URL struct {
			Template string `xml:"template,attr"`
		} `xml:"Url"`
	}
	if err := xml.Unmarshal(get(find(catalogFeed.Links, "search").Href, 200).Body.Bytes(), &desc); err != nil {
		t.Fatal(err)
	}
	search := strings.Replace(desc.URL.Template, "{searchTerms}", url.QueryEscape("Sea & 星"), 1)
	next := find(feed(search).Links, "next").Href
	u, err := url.Parse(next)
	if err != nil || u.Query().Get("query") != "Sea & 星" || len(feed(next).Entries) != 1 {
		t.Fatal(next)
	}
	links := books.Entries[0].Links
	for _, l := range links {
		if l.Rel == "http://opds-spec.org/acquisition" {
			t.Fatal("download forbidden")
		}
	}
	get(find(links, "http://opds-spec.org/image/thumbnail").Href, 200)
	const rel = "http://vaemendis.net/opds-pse/stream"
	stream := find(links, rel)
	if stream.Count != 2 || stream.Type != "image/png" || !strings.Contains(stream.Href, "{pageNumber}") {
		t.Fatal(stream)
	}
	page := func(n string) string { return strings.Replace(stream.Href, "{pageNumber}", n, 1) }
	for i := 0; i < 2; i++ {
		w := get(page(fmt.Sprint(i)), 200)
		img, err := png.Decode(w.Body)
		if err != nil || img.Bounds().Dx() != (i+1)*8 || w.Header().Get("Content-Type") != stream.Type {
			t.Fatalf("page %d: %v", i, err)
		}
	}
	for _, n := range []string{"-1", "2", "x", "9223372036854775807"} {
		get(page(n), 404)
	}
	if err = accounts.SetDownload(1, true); err != nil {
		t.Fatal(err)
	}
	dl := find(feed(library).Entries[0].Links, "http://opds-spec.org/acquisition").Href
	if !bytes.Equal(get(dl, 200).Body.Bytes(), data.Bytes()) {
		t.Fatal("download differs")
	}
	id := strings.TrimSuffix(strings.TrimPrefix(dl, "/api/books/"), "/file")
	if n, err := progress.RecordedPage(1, id); err != nil || n != 0 {
		t.Fatalf("unexpected progress %d: %v", n, err)
	}
	if err = accounts.SetLibraryPermissions(1, map[string]bool{libID: false}); err != nil {
		t.Fatal(err)
	}
	get(library, 404)
	get(page("0"), 404)
	if len(feed(search).Entries) > 0 {
		t.Error("search leaked books")
	}
}

func TestOPDSAtomDocumentTypes(t *testing.T) {
	for _, name := range []string{"colors.pdf", "panels.epub"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile("../archive/testdata/" + name)
			if err != nil {
				t.Fatal(err)
			}
			_, app, path, secret := namedPageFixture(t, name, data)
			id := strings.TrimPrefix(path, "/api/books/")
			r := httptest.NewRequest("GET", "/opds/v1.2/books/"+id+"/pages/0", nil)
			r.SetBasicAuth("reader@example.test", secret)
			w := httptest.NewRecorder()
			app.ServeHTTP(w, r)
			if name == "panels.epub" {
				if w.Code != 404 {
					t.Fatalf("EPUB should not stream: %d", w.Code)
				}
				return
			}
			if _, err := jpeg.Decode(w.Body); err != nil || w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" {
				t.Fatalf("expected the PDF renderer's JPEG, got %d %s", w.Code, w.Header().Get("Content-Type"))
			}
		})
	}
}
