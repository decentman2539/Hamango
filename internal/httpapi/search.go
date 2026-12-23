package httpapi

import (
	"net/http"
	"strings"

	"hamango/internal/catalog"
	obs "hamango/internal/observability"
)

func registerGroupSearch(mux routes, lib *catalog.Library, lists *catalog.ReadLists, collections *catalog.Collections, tags *catalog.Tags) {
	mux.HandleFunc("GET /api/search/{kind}", func(w http.ResponseWriter, r *http.Request) {
		search := collections.SearchNames
		switch r.PathValue("kind") {
		case "collections":
		case "readlists":
			search = lists.ForUser(currentUser(r).ID).SearchNames
		default:
			http.NotFound(w, r)
			return
		}
		page, valid := parsePage(r.URL.Query().Get("page"), maxCatalogPage)
		term := strings.TrimSpace(r.URL.Query().Get("q"))
		q := r.URL.Query()
		byTag := r.PathValue("kind") == "collections" && (q.Has("tag") || q.Has("excludeTag"))
		if !valid || term == "" && !byTag {
			http.Error(w, "无效搜索条件", 400)
			return
		}
		if byTag {
			f, ok := collectionSearch(w, r, tags)
			if !ok {
				return
			}
			rows, err := filteredFolders(r, collections, lib, tags, 0, f)
			if err != nil {
				obs.Fail(w, err, "无法搜索合集", 500)
				return
			}
			items := []catalog.NamedList{}
			for _, row := range rows[min(len(rows), (page-1)*24):min(len(rows), page*24)] {
				items = append(items, catalog.NamedList{ID: row.ID, Name: row.Name})
			}
			writeJSON(w, r, map[string]any{"items": items, "total": len(rows)}, true)
			return
		}
		scope, err := visibleLibraries(lib, r, "")
		if err != nil {
			obs.Fail(w, err, "无法读取书库", 500)
			return
		}
		matches, err := search(r.Context(), term, scope, currentUser(r).Admin, (page-1)*24)
		if err != nil {
			obs.Fail(w, err, "无法搜索", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, map[string]any{"items": matches[:min(24, len(matches))], "more": len(matches) > 24})
	})
}
