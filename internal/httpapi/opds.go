package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"mangagopher/internal/access"
	"mangagopher/internal/catalog"
)

const opdsType = "application/opds+json"
const opdsRoot = "/opds/v2/catalog"

type opdsLink struct {
	Href      string `json:"href"`
	Type      string `json:"type"`
	Rel       string `json:"rel,omitempty"`
	Title     string `json:"title,omitempty"`
	Templated bool   `json:"templated,omitempty"`
}
type publication struct {
	Metadata map[string]any `json:"metadata"`
	Links    []opdsLink     `json:"links"`
	Images   []opdsLink     `json:"images"`
}

func opdsBook(book catalog.Book, download bool) publication {
	base := "/api/books/" + book.ID
	pub := publication{
		Metadata: map[string]any{"title": book.Title, "identifier": "urn:mangagopher:book:" + book.ID, "numberOfPages": book.Pages},
		Links:    []opdsLink{{Href: "/#/book/" + book.ID, Type: "text/html", Rel: "alternate"}},
		Images:   []opdsLink{{Href: base + "/cover", Type: "image/jpeg"}},
	}
	if book.Writer != "" {
		pub.Metadata["author"] = book.Writer
	}
	if book.Summary != "" {
		pub.Metadata["description"] = book.Summary
	}
	if download {
		formats := map[string]string{".cbz": "application/vnd.comicbook+zip", ".zip": "application/zip", ".cbr": "application/vnd.comicbook-rar", ".rar": "application/vnd.rar", ".pdf": "application/pdf", ".epub": "application/epub+zip"}
		pub.Links = append(pub.Links, opdsLink{Href: base + "/file", Type: formats[strings.ToLower(filepath.Ext(book.Source))], Rel: "http://opds-spec.org/acquisition"})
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

func opdsSeriesLink(series catalog.SeriesCard) opdsLink {
	return opdsLink{Href: "/opds/v2/libraries/" + strconv.FormatInt(series.LibraryID, 10) + "/series/" + url.PathEscape(series.Series), Type: opdsType, Title: series.Series}
}

const size = 24

func writeOPDSPage(w http.ResponseWriter, r *http.Request, title, term string, page, total int, feed map[string]any, extra []opdsLink) {
	path := r.URL.EscapedPath()
	links := []opdsLink{opdsPageLink(path, term, page, "self"), {Href: opdsRoot, Type: opdsType, Rel: "start"}, opdsSearchLink}
	links = append(links, extra...)
	if page > 1 {
		links = append(links, opdsPageLink(path, term, page-1, "previous"))
	}
	if page*size < total {
		links = append(links, opdsPageLink(path, term, page+1, "next"))
	}
	feed["links"] = links
	feed["metadata"] = map[string]any{"title": title, "numberOfItems": total, "itemsPerPage": size, "currentPage": page}
	w.Header().Set("Content-Type", opdsType)
	json.NewEncoder(w).Encode(feed)
}

func registerOPDS(mux *http.ServeMux, lib *catalog.Library, store *catalog.Tags) {
	mux.HandleFunc("GET "+opdsRoot, func(w http.ResponseWriter, r *http.Request) {
		sources, err := lib.Sources()
		if err != nil {
			http.Error(w, "无法读取书库", 500)
			return
		}
		navigation := groupLinks()
		for _, source := range sources {
			if currentUser(r).CanRead(source.ID) {
				navigation = append(navigation, opdsLink{Href: "/opds/v2/libraries/" + strconv.FormatInt(source.ID, 10), Title: source.Name, Type: opdsType})
			}
		}
		w.Header().Set("Content-Type", opdsType)
		json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]string{"title": "MangaGopher"}, "links": []opdsLink{{Href: opdsRoot, Rel: "self", Type: opdsType}, opdsSearchLink}, "navigation": navigation})
	})
	feedHandler := func(browse bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			term := r.URL.Query().Get("query")
			title := "卷册"
			if r.URL.Path == "/opds/v2/search" {
				title = "搜索结果"
			}
			libraries, err := visibleLibraries(lib, r, r.PathValue("id"))
			if err != nil {
				http.Error(w, "无法读取书库", 500)
				return
			}
			if r.PathValue("id") != "" && len(libraries) != 1 {
				http.NotFound(w, r)
				return
			}
			page := 1
			if r.URL.Query().Has("page") {
				page, err = strconv.Atoi(r.URL.Query().Get("page"))
			}
			if err != nil || page < 1 || page > 100000000 {
				http.Error(w, "无效页码", 400)
				return
			}
			user := currentUser(r)
			var total int
			feed := map[string]any{}

			if browse {
				series, err := store.SeriesPage(libraries, term, size, (page-1)*size)
				if err != nil {
					http.Error(w, "无法查询系列", 500)
					return
				}
				nav := make([]opdsLink, 0, len(series.Items))
				for _, item := range series.Items {
					nav = append(nav, opdsSeriesLink(item))
				}
				title = "系列"
				total = series.Total
				feed["navigation"] = nav
			} else {
				series := r.PathValue("series")
				if series != "" {
					title = series
				}
				shelf, err := store.Shelf(catalog.ShelfFilter{Series: series, Search: term, Libraries: libraries, UserID: user.ID, Limit: size, Offset: (page - 1) * size})
				if err != nil {
					http.Error(w, "无法查询书目", 500)
					return
				}
				total = shelf.Total
				feed["publications"] = shelfPublications(lib, shelf, user)
			}
			var extra []opdsLink
			if !browse && r.PathValue("series") == "" && r.PathValue("id") != "" {
				extra = append(extra, opdsLink{Href: r.URL.EscapedPath() + "/browse", Type: opdsType, Title: "按系列浏览", Rel: "subsection"})
			}
			writeOPDSPage(w, r, title, term, page, total, feed, extra)
		}
	}
	publications := feedHandler(false)
	mux.HandleFunc("GET /opds/v2/libraries/{id}/browse", feedHandler(true))
	mux.HandleFunc("GET /opds/v2/libraries/{id}/series/{series}", publications)
	mux.HandleFunc("GET /opds/v2/libraries/{id}", publications)
	mux.HandleFunc("GET /opds/v2/search", publications)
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
