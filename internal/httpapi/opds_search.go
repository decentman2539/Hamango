package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"mangagopher/internal/catalog"
)

type searchGroup struct {
	Metadata     map[string]any `json:"metadata"`
	Links        []opdsLink     `json:"links,omitempty"`
	Navigation   []opdsLink     `json:"navigation,omitempty"`
	Publications []publication  `json:"publications,omitempty"`
}

func registerOPDSSearch(mux *http.ServeMux, lib *catalog.Library, store *catalog.Tags, lists *catalog.ReadLists, collections *catalog.Collections) {
	mux.HandleFunc("GET /opds/v2/search/groups", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		page, valid := catalogPage(query)
		if !valid {
			http.Error(w, "无效页码", 400)
			return
		}
		term := query.Get("query")
		offset := (page - 1) * size
		sources, err := readableSources(lib, currentUser(r))
		scope := libraryScope(sources, "")
		if err != nil {
			http.Error(w, "无法读取书库", 500)
			return
		}
		user := currentUser(r)
		series, err := store.SeriesPage(r.Context(), scope, term, size, offset)
		if err != nil {
			http.Error(w, "无法搜索系列", 500)
			return
		}
		shelf, err := store.Shelf(r.Context(), catalog.ShelfFilter{Libraries: scope, UserID: user.ID, Search: term, Limit: size, Offset: offset})
		if err != nil {
			http.Error(w, "无法搜索卷册", 500)
			return
		}
		groups := []searchGroup{}
		if len(series.Items) > 0 {
			group := searchGroup{Metadata: map[string]any{"title": "系列"}}
			keys := publicLibraryKeys(sources)
			for _, item := range series.Items {
				group.Navigation = append(group.Navigation, opdsSeriesLink(keys[item.LibraryID], item.SeriesRef))
			}
			groups = append(groups, group)
		}
		if books := shelfPublications(lib, shelf, user); len(books) > 0 {
			groups = append(groups, searchGroup{
				Metadata:     map[string]any{"title": "卷册", "numberOfItems": shelf.Total},
				Links:        []opdsLink{opdsPageLink("/opds/v2/search", term, page, "self")},
				Publications: books,
			})
		}
		more := page*size < max(series.Total, shelf.Total)
		for _, category := range []struct {
			title, path string
			search      func(context.Context, string, []int64, bool, int) ([]catalog.NamedList, error)
		}{{"系列合集", "/opds/v2/collections/", collections.SearchNames}, {"阅读列表", "/opds/v2/readlists/", lists.SearchNames}} {
			matches, err := category.search(r.Context(), term, scope, false, offset)
			if err != nil {
				http.Error(w, "无法搜索"+category.title, 500)
				return
			}
			if len(matches) == 0 {
				continue
			}
			more = more || len(matches) > size
			group := searchGroup{Metadata: map[string]any{"title": category.title}}
			for _, match := range matches[:min(size, len(matches))] {
				group.Navigation = append(group.Navigation, opdsLink{Href: category.path + strconv.FormatInt(match.ID, 10), Type: opdsType, Title: match.Name, Rel: "subsection"})
			}
			groups = append(groups, group)
		}
		path := r.URL.EscapedPath()
		links := []opdsLink{opdsPageLink(path, term, page, "self"), {Href: opdsRoot, Type: opdsType, Rel: "start"}, opdsSearchLink}
		if page > 1 {
			links = append(links, opdsPageLink(path, term, page-1, "previous"))
		}
		if more {
			links = append(links, opdsPageLink(path, term, page+1, "next"))
		}
		w.Header().Set("Content-Type", opdsType)
		json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]string{"title": "搜索结果"}, "links": links, "groups": groups})
	})
}
