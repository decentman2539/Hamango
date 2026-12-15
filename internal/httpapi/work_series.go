package httpapi

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"mangagopher/internal/catalog"
	obs "mangagopher/internal/observability"
)

func collectionSearch(w http.ResponseWriter, r *http.Request, s *catalog.Tags) (catalog.CollectionFilter, bool) {
	q := r.URL.Query()
	if len(q["tag"])+len(q["excludeTag"]) > maxTagFilters {
		http.Error(w, "标签过多", 400)
		return catalog.CollectionFilter{}, false
	}
	f, err := s.CollectionSearch(q.Get("q"), q["tag"], q["excludeTag"])
	if err != nil {
		obs.Fail(w, err, "无法查询合集标签", 500)
		return f, false
	}
	return f, true
}

func registerWorkSeries(mux routes, lib *catalog.Library, store *catalog.Tags) {
	read := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		page, valid := catalogPage(q)
		if !valid {
			http.Error(w, "无效页码", http.StatusBadRequest)
			return
		}
		const size = 24
		offset := (page - 1) * size
		user := currentUser(r)
		started := time.Now()
		w.Header().Set("Cache-Control", "private, no-store")
		var response any
		var err error
		var count int
		if id := r.PathValue("id"); id == "" {
			var items []catalog.SeriesSummary
			var total int
			filter, ok := collectionSearch(w, r, store)
			if !ok {
				return
			}
			items, total, err = store.WorkSeriesPage(r.Context(), lib, user.CanRead, filter, offset, size)
			count = len(items)
			response = map[string]any{"items": items, "total": total}
		} else {
			var name string
			var members catalog.WorkMembers
			name, members, err = store.WorkSeriesMembers(r.Context(), lib, id, user.ID, user.CanRead, offset, size, q.Get("editions") == "all")
			count = len(members.Items)
			response = map[string]any{"id": id, "name": name, "tags": members.Tags, "editions": members.Editions, "aliases": members.Aliases, "items": members.Items, "total": members.Total}
		}
		obs.Note(r.Context(), obs.Elapsed("query_ms", started), slog.Int("items", count))
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			obs.Fail(w, err, "无法加载自动合集", http.StatusInternalServerError)
			return
		}
		writeJSON(w, r, response, true)
	}
	mux.HandleFunc("GET /api/work-series", read)
	mux.HandleFunc("GET /api/work-series/{id}", read)
}
