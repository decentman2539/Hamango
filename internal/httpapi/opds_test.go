package httpapi

import (
	"mangagopher/internal/catalog"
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
