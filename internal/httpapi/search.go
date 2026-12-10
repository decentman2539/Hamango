package httpapi

import (
	"encoding/json"
	"mangagopher/internal/catalog"
	"net/http"
	"strings"
)

func registerGroupSearch(mux *http.ServeMux, lib *catalog.Library, lists *catalog.ReadLists, collections *catalog.Collections) {
	mux.HandleFunc("GET /api/search/{kind}", func(w http.ResponseWriter, r *http.Request) {
		search := lists.SearchNames
		switch r.PathValue("kind") {
		case "collections":
			search = collections.SearchNames
		case "readlists":
		default:
			http.NotFound(w, r)
			return
		}
		page, valid := parsePage(r.URL.Query().Get("page"), maxCatalogPage)
		term := strings.TrimSpace(r.URL.Query().Get("q"))
		if !valid || term == "" {
			http.Error(w, "无效搜索条件", 400)
			return
		}
		scope, err := visibleLibraries(lib, r, "")
		if err != nil {
			http.Error(w, "无法读取书库", 500)
			return
		}
		matches, err := search(r.Context(), term, scope, currentUser(r).Admin, (page-1)*24)
		if err != nil {
			http.Error(w, "无法搜索", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"items": matches[:min(24, len(matches))], "more": len(matches) > 24})
	})
}
