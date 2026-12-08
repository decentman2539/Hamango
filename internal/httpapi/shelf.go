package httpapi

import (
	"encoding/json"
	"mangagopher/internal/catalog"
	"net/http"
	"strconv"
)

func registerShelf(mux *http.ServeMux, lib *catalog.Library, store *catalog.Tags) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		sources, err := lib.Sources()
		if err != nil {
			http.Error(w, "无法读取书库", 500)
			return
		}
		var allowed []int64
		for _, source := range sources {
			if currentUser(r).CanRead(source.ID) && (query.Get("library") == "" || query.Get("library") == strconv.FormatInt(source.ID, 10)) {
				allowed = append(allowed, source.ID)
			}
		}
		var response any
		if r.URL.Path == "/api/shelf/tags" {
			response, err = store.ShelfTags(allowed)
		} else {
			page := 1
			if query.Has("page") {
				page, err = strconv.Atoi(query.Get("page"))
			}
			if err != nil || page < 1 || page > 100000000 || len(query["tag"]) > 64 {
				http.Error(w, "无效筛选或页码", 400)
				return
			}
			response, err = store.Shelf(catalog.ShelfFilter{Libraries: allowed, Search: query.Get("q"), Series: query.Get("series"), Tags: query["tag"], Limit: 24, Offset: (page - 1) * 24})
		}
		if err != nil {
			http.Error(w, "书架查询失败", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(response)
	}
	mux.HandleFunc("GET /api/shelf", handler)
	mux.HandleFunc("GET /api/shelf/tags", handler)
}
