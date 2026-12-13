package httpapi

import (
	"mangagopher/internal/catalog"
	"net/url"
	"strconv"
	"testing"
)

func TestOPDSPublicationDownloadPermission(t *testing.T) {
	b := catalog.Book{ID: "book", Source: "Moon.CBZ", Pages: 3}
	for _, allowed := range []bool{false, true} {
		pub := opdsBook(b, allowed)
		found := false
		for _, link := range pub.Links {
			if link.Rel == "http://opds-spec.org/acquisition" {
				found = true
				if link.Type != "application/vnd.comicbook+zip" {
					t.Fatal(link)
				}
			}
		}
		if allowed != found || len(pub.Images) != 1 {
			t.Fatal(pub)
		}
	}
}

func TestOPDSSearchPageLinks(t *testing.T) {
	link := opdsPageLink("/opds/v2/search", "月 & 海", 2, "next")
	u, err := url.Parse(link.Href)
	if err != nil || u.Query().Get("query") != "月 & 海" || u.Query().Get("page") != "2" || link.Rel != "next" {
		t.Fatal(link, err)
	}
}

func TestOPDSSeriesLinkPreservesIdentity(t *testing.T) {
	link := opdsSeriesLink("03PUBLICKEY42", catalog.SeriesRef{LibraryID: 2, Series: "春 & 秋 #1"})
	u, err := url.Parse(link.Href)
	if err != nil || u.Path != "/opds/v2/libraries/03PUBLICKEY42/series/春 & 秋 #1" || u.Fragment != "" || link.Title != "春 & 秋 #1" {
		t.Fatal(link, err)
	}
}

func TestCollectionSeriesPage(t *testing.T) {
	members := make([]catalog.SeriesRef, size+2)
	for i := range members {
		members[i] = catalog.SeriesRef{LibraryID: int64(i%2 + 1), Series: "春 / 秋 " + strconv.Itoa(i)}
	}
	for _, offset := range []int{0, size, 2 * size} {
		keys := map[int64]string{1: "KEY1", 2: "KEY2"}
		page := collectionSeriesPage(members, offset, keys)
		if page == nil || len(page) != min(size, max(0, len(members)-offset)) {
			t.Fatalf("offset %d, page length %d", offset, len(page))
		}
		for i, link := range page {
			if want := opdsSeriesLink(keys[members[offset+i].LibraryID], members[offset+i]); link != want {
				t.Fatalf("offset %d item %d: got %+v want %+v", offset, i, link, want)
			}
		}
	}
}

func BenchmarkCollectionSeriesPage(b *testing.B) {
	members := make([]catalog.SeriesRef, 3000)
	for i := range members {
		members[i] = catalog.SeriesRef{LibraryID: 1, Series: "春 / 秋 " + strconv.Itoa(i)}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		collectionSeriesPage(members, size, map[int64]string{1: "KEY1"})
	}
}
