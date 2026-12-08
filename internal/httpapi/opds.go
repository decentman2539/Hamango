package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"mangagopher/internal/catalog"
)

const opdsType = "application/opds+json"
const opdsRoot = "/opds/v2/catalog"

type opdsLink struct {
	Href  string `json:"href"`
	Type  string `json:"type"`
	Rel   string `json:"rel,omitempty"`
	Title string `json:"title,omitempty"`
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

func registerOPDS(mux *http.ServeMux, lib *catalog.Library, store *catalog.Tags) {
	mux.HandleFunc("GET "+opdsRoot, func(w http.ResponseWriter, r *http.Request) {
		sources, err := lib.Sources()
		if err != nil {
			http.Error(w, "无法读取书库", 500)
			return
		}
		navigation := []opdsLink{}
		for _, source := range sources {
			if currentUser(r).CanRead(source.ID) {
				navigation = append(navigation, opdsLink{Href: "/opds/v2/libraries/" + strconv.FormatInt(source.ID, 10), Title: source.Name, Type: opdsType})
			}
		}
		w.Header().Set("Content-Type", opdsType)
		json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]string{"title": "MangaGopher"}, "links": []opdsLink{{Href: opdsRoot, Rel: "self", Type: opdsType}}, "navigation": navigation})
	})
	mux.HandleFunc("GET /opds/v2/libraries/{id}", func(w http.ResponseWriter, r *http.Request) {
		libraries, err := visibleLibraries(lib, r, r.PathValue("id"))
		if err != nil {
			http.Error(w, "无法读取书库", 500)
			return
		}
		if len(libraries) != 1 {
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
		const size = 24
		shelf, err := store.Shelf(catalog.ShelfFilter{Libraries: libraries, UserID: user.ID, Limit: size, Offset: (page - 1) * size})
		if err != nil {
			http.Error(w, "无法查询书目", 500)
			return
		}
		books := make([]publication, 0, len(shelf.Items))
		for _, item := range shelf.Items {
			if book, ok := lib.Lookup(item.ID); ok && book.LibraryID == libraries[0] {
				books = append(books, opdsBook(book, user.Download))
			}
		}
		pageLink := func(number int, rel string) opdsLink {
			query := url.Values{"page": {strconv.Itoa(number)}}
			return opdsLink{Href: r.URL.Path + "?" + query.Encode(), Type: opdsType, Rel: rel}
		}
		links := []opdsLink{pageLink(page, "self"), {Href: opdsRoot, Type: opdsType, Rel: "start"}}
		if page > 1 {
			links = append(links, pageLink(page-1, "previous"))
		}
		if page*size < shelf.Total {
			links = append(links, pageLink(page+1, "next"))
		}
		w.Header().Set("Content-Type", opdsType)
		json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"title": "卷册", "numberOfItems": shelf.Total, "itemsPerPage": size, "currentPage": page}, "links": links, "publications": books})
	})
}
