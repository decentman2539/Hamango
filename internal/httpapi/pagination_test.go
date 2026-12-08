package httpapi

import (
	"net/url"
	"testing"
)

func TestCatalogPageBoundaries(t *testing.T) {
	for _, sample := range []struct {
		query string
		page  int
		valid bool
	}{
		{"", 1, true}, {"page=1", 1, true}, {"page=100000000", 100000000, true},
		{"page=", 0, false}, {"page=0", 0, false}, {"page=-1", 0, false},
		{"page=100000001", 0, false}, {"page=2.5", 0, false},
	} {
		values, err := url.ParseQuery(sample.query)
		if err != nil {
			t.Fatal(err)
		}
		page, valid := catalogPage(values)
		if valid != sample.valid || valid && page != sample.page {
			t.Errorf("%q: got page %d, valid %v", sample.query, page, valid)
		}
	}
}
