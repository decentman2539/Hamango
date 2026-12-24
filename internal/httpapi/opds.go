package httpapi

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"hamango/internal/access"
	"hamango/internal/archive"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
)

const opdsType = "application/opds+json"
const opdsRoot = "/opds/v2/catalog"

type opdsLink struct {
	Href       string `json:"href"`
	Type       string `json:"type"`
	Rel        string `json:"rel,omitempty"`
	Title      string `json:"title,omitempty"`
	Templated  bool   `json:"templated,omitempty"`
	navigation bool
}
type publicationMetadata struct {
	Title         string `json:"title"`
	Identifier    string `json:"identifier"`
	NumberOfPages int    `json:"numberOfPages"`
	Author        string `json:"author,omitempty"`
	Description   string `json:"description,omitempty"`
}
type publication struct {
	Metadata   publicationMetadata `json:"metadata"`
	modified   string
	streamID   string
	streamType string
	Links      []opdsLink `json:"links"`
	Images     []opdsLink `json:"images"`
}

// A PSE template advertises one image format for the entire volume.
func pseMediaType(book catalog.Book) string {
	switch {
	case book.Pages <= 0, strings.EqualFold(filepath.Ext(book.Source), ".epub"):
		return ""
	case archive.IsPDF(book.Source):
		return "image/jpeg"
	default:
		return "image/png"
	}
}

func opdsBook(book catalog.Book, download bool) publication {
	base := "/api/books/" + book.ID
	pub := publication{
		Metadata: publicationMetadata{
			Title: book.Title, Identifier: "urn:hamango:book:" + book.ID,
			NumberOfPages: book.Pages, Author: book.Writer, Description: book.Summary,
		},
		modified: book.Modified,
		Links:    []opdsLink{{Href: "/#/book/" + book.ID, Type: "text/html", Rel: "alternate"}},
		Images:   []opdsLink{{Href: base + "/cover", Type: "image/jpeg"}},
	}
	pub.streamID, pub.streamType = book.ID, pseMediaType(book)
	if download {
		pub.Links = append(pub.Links, opdsLink{Href: base + "/file", Type: archive.BookMediaType(book.Source), Rel: "http://opds-spec.org/acquisition"})
	}
	return pub
}

var opdsSearchLink = opdsLink{Href: "/opds/v2/search/groups{?query}", Type: opdsType, Rel: "search", Title: "搜索", Templated: true}

func opdsPageLink(path, term string, number int, rel string) opdsLink {
	params := url.Values{"page": {strconv.Itoa(number)}}
	if term != "" {
		params.Set("query", term)
	}
	return opdsLink{Href: path + "?" + params.Encode(), Type: opdsType, Rel: rel}
}

func opdsSeriesLink(series catalog.SeriesRef) opdsLink {
	return opdsLink{Href: "/opds/v2/libraries/" + series.LibraryID + "/series/" + url.PathEscape(series.Series), Type: opdsType, Title: series.Series}
}

const size = 24

type opdsEntries struct {
	navigation   []opdsLink
	publications []publication
}

// The same query and access checks serve both catalog representations.
func registerOPDSFeed(mux routes, path string, handler http.HandlerFunc) {
	mux.HandleFunc("GET "+path, handler)
	mux.HandleFunc("GET "+atomPath(path), handler)
}

func writeOPDSPage(w http.ResponseWriter, r *http.Request, title, term string, page, total int, entries opdsEntries, extra []opdsLink) {
	path := r.URL.EscapedPath()
	links := []opdsLink{opdsPageLink(path, term, page, "self"), {Href: opdsRoot, Type: opdsType, Rel: "start"}, opdsSearchLink}
	links = append(links, extra...)
	if page > 1 {
		links = append(links, opdsPageLink(path, term, page-1, "previous"))
	}
	if page*size < total {
		links = append(links, opdsPageLink(path, term, page+1, "next"))
	}
	if isAtomRequest(r) {
		writeAtom(w, title, links, entries)
		return
	}
	feed := map[string]any{"links": links}
	if entries.navigation != nil {
		feed["navigation"] = entries.navigation
	} else {
		feed["publications"] = entries.publications
	}
	feed["metadata"] = map[string]any{"title": title, "numberOfItems": total, "itemsPerPage": size, "currentPage": page}
	w.Header().Set("Content-Type", opdsType)
	encodeJSON(w, feed)
}

func registerOPDS(mux routes, lib *catalog.Library, store *catalog.Tags) {
	mux.HandleFunc("GET "+atomSearch, writeOpenSearch)
	registerOPDSFeed(mux, opdsRoot, func(w http.ResponseWriter, r *http.Request) {
		sources, err := lib.Sources()
		if err != nil {
			obs.Fail(w, err, "无法读取书库", 500)
			return
		}
		navigation := groupLinks()
		for _, source := range sources {
			if currentUser(r).CanRead(source.ID) {
				navigation = append(navigation, opdsLink{Href: "/opds/v2/libraries/" + source.ID, Title: source.Name, Type: opdsType})
			}
		}
		links := []opdsLink{{Href: opdsRoot, Rel: "self", Type: opdsType}, opdsSearchLink}
		if isAtomRequest(r) {
			links = append(links, opdsLink{Href: opdsRoot, Rel: "start"})
			writeAtom(w, "Hamango", links, opdsEntries{navigation: navigation})
			return
		}
		w.Header().Set("Content-Type", opdsType)
		encodeJSON(w, map[string]any{"metadata": map[string]string{"title": "Hamango"}, "links": links, "navigation": navigation})
	})
	feedHandler := func(browse bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			term := r.URL.Query().Get("query")
			title := "卷册"
			if r.PathValue("id") == "" {
				title = "搜索结果"
			}
			sources, err := readableSources(lib, currentUser(r))
			libraries := libraryScope(sources, r.PathValue("id"))
			if err != nil {
				obs.Fail(w, err, "无法读取书库", 500)
				return
			}
			if r.PathValue("id") != "" && len(libraries) != 1 {
				http.NotFound(w, r)
				return
			}
			page, valid := catalogPage(r.URL.Query())
			if !valid {
				http.Error(w, "无效页码", 400)
				return
			}
			user := currentUser(r)
			var total int
			var feed opdsEntries

			if browse {
				series, err := store.SeriesPage(r.Context(), libraries, term, size, (page-1)*size)
				if err != nil {
					obs.Fail(w, err, "无法查询系列", 500)
					return
				}

				nav := make([]opdsLink, 0, len(series.Items))
				for _, item := range series.Items {
					nav = append(nav, opdsSeriesLink(item.SeriesRef))
				}
				title = "系列"
				total = series.Total
				feed.navigation = nav
			} else {
				series := r.PathValue("series")
				if series != "" {
					title = series
				}
				shelf, err := store.Shelf(r.Context(), catalog.ShelfFilter{Series: series, Search: term, Libraries: libraries, UserID: user.ID, Limit: size, Offset: (page - 1) * size})
				if err != nil {
					obs.Fail(w, err, "无法查询书目", 500)
					return
				}
				total = shelf.Total
				feed.publications = shelfPublications(lib, shelf, user)
			}
			var extra []opdsLink
			if !browse && r.PathValue("series") == "" && r.PathValue("id") != "" {
				extra = append(extra, opdsLink{Href: r.URL.EscapedPath() + "/browse", Type: opdsType, Title: "按系列浏览", Rel: "subsection"})
			}
			writeOPDSPage(w, r, title, term, page, total, feed, extra)
		}
	}
	publications := feedHandler(false)
	registerOPDSFeed(mux, "/opds/v2/libraries/{id}/browse", feedHandler(true))
	registerOPDSFeed(mux, "/opds/v2/libraries/{id}/series/{series}", publications)
	registerOPDSFeed(mux, "/opds/v2/libraries/{id}", publications)
	registerOPDSFeed(mux, "/opds/v2/search", publications)
}

func shelfPublications(lib *catalog.Library, shelf catalog.ShelfPage, user access.User) []publication {
	books := make([]publication, 0, len(shelf.Items))
	for _, item := range shelf.Items {
		if book, ok := lib.Lookup(item.ID); ok && book.LibraryID == item.LibraryID && user.CanRead(book.LibraryID) {
			books = append(books, opdsBook(book, user.Download))
		}
	}
	return books
}
