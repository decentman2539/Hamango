package httpapi

import (
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	obs "hamango/internal/observability"
)

const (
	atomPrefix     = "/opds/v1.2/"
	atomSearch     = atomPrefix + "opensearch.xml"
	openSearchType = "application/opensearchdescription+xml"
	atomType       = "application/atom+xml;profile=opds-catalog;kind="
	atomNav        = atomType + "navigation"
	atomBooks      = atomType + "acquisition"
)

func isAtomRequest(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, atomPrefix) }

func atomPath(href string) string {
	if path, ok := strings.CutPrefix(href, "/opds/v2/"); ok {
		return atomPrefix + path
	}
	return href
}

func writeOpenSearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", openSearchType)
	if _, err := io.WriteString(w, xml.Header+`<OpenSearchDescription xmlns="http://a9.com/-/spec/opensearch/1.1/">
<ShortName>Hamango</ShortName><Description>搜索漫画</Description>
<Url type="`+atomBooks+`" template="`+atomPrefix+`search?query={searchTerms}"/>
</OpenSearchDescription>`); err != nil {
		obs.Failed(w, err, "opds.search")
	}
}

type atomLink struct {
	Rel   string `xml:"rel,attr"`
	Type  string `xml:"type,attr"`
	Href  string `xml:"href,attr"`
	Title string `xml:"title,attr,omitempty"`
	Count int    `xml:"pse:count,attr,omitempty"`
}
type atomAuthor struct {
	Name string `xml:"name"`
}
type atomEntry struct {
	ID      string      `xml:"id"`
	Title   string      `xml:"title"`
	Updated string      `xml:"updated"`
	Author  *atomAuthor `xml:"author,omitempty"`
	Summary string      `xml:"summary,omitempty"`
	Links   []atomLink  `xml:"link"`
}
type atomFeed struct {
	XMLName xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	PSE     string      `xml:"xmlns:pse,attr"`
	ID      string      `xml:"id"`
	Title   string      `xml:"title"`
	Updated string      `xml:"updated"`
	Author  atomAuthor  `xml:"author"`
	Links   []atomLink  `xml:"link"`
	Entries []atomEntry `xml:"entry"`
}

func atomID(href string) string { return "urn:hamango:opds:" + url.PathEscape(href) }

func writeAtom(w http.ResponseWriter, title string, links []opdsLink, entries opdsEntries) {
	kind := atomBooks
	if entries.navigation != nil {
		kind = atomNav
	}
	f := atomFeed{PSE: "http://vaemendis.net/opds-pse/ns", Title: title, Updated: time.Now().UTC().Format(time.RFC3339), Author: atomAuthor{"Hamango"}}
	for _, l := range links {
		link := atomLink{Rel: l.Rel, Type: kind, Href: atomPath(l.Href), Title: l.Title}
		switch l.Rel {
		case "self":
			f.ID = atomID(link.Href)
		case "search":
			link.Href, link.Type = atomSearch, openSearchType
		case "start", "subsection":
			link.Type = atomNav
		}
		f.Links = append(f.Links, link)
	}
	for _, l := range entries.navigation {
		href := atomPath(l.Href)
		typ := atomBooks
		if l.navigation {
			typ = atomNav
		}
		f.Entries = append(f.Entries, atomEntry{ID: atomID(href), Title: l.Title, Updated: f.Updated, Links: []atomLink{{Rel: "subsection", Type: typ, Href: href}}})
	}
	for _, pub := range entries.publications {
		m := pub.Metadata
		e := atomEntry{ID: m.Identifier, Title: m.Title, Updated: pub.modified, Summary: m.Description}
		if m.Author != "" {
			e.Author = &atomAuthor{m.Author}
		}
		for _, img := range pub.Images {
			for _, rel := range []string{"http://opds-spec.org/image", "http://opds-spec.org/image/thumbnail"} {
				e.Links = append(e.Links, atomLink{Rel: rel, Href: img.Href, Type: img.Type})
			}
		}
		for _, l := range pub.Links {
			e.Links = append(e.Links, atomLink{Rel: l.Rel, Href: l.Href, Type: l.Type})
		}
		if pub.streamType != "" {
			e.Links = append(e.Links, atomLink{Rel: "http://vaemendis.net/opds-pse/stream", Type: pub.streamType, Href: atomPrefix + "books/" + pub.streamID + "/pages/{pageNumber}", Count: m.NumberOfPages})
		}
		f.Entries = append(f.Entries, e)
	}
	data, err := xml.Marshal(f)
	if err != nil {
		obs.Fail(w, err, "无法生成 OPDS 目录", 500)
		return
	}
	w.Header().Set("Content-Type", kind)
	if _, err = io.WriteString(w, xml.Header); err == nil {
		_, err = w.Write(data)
	}
	if err != nil {
		obs.Failed(w, err, "opds.feed")
	}
}
