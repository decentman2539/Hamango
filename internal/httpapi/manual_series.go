package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mangagopher/internal/catalog"
	obs "mangagopher/internal/observability"
)

func registerManualSeries(mux routes, store *catalog.Collections, lib *catalog.Library, tags *catalog.Tags) {
	if store == nil || tags == nil {
		return
	}
	store.BindManualSeries(tags)
	read := func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		q := r.URL.Query()
		page, ok := catalogPage(q)
		if !ok {
			http.Error(w, "无效页码", 400)
			return
		}
		u := currentUser(r)
		const size = 24
		start := (page - 1) * size
		id := r.PathValue("id")
		w.Header().Set("Cache-Control", "private, no-store")
		if id == "" {
			filter, ok := collectionSearch(w, r, tags)
			if !ok {
				return
			}
			items, total, err := store.ManualPage(r.Context(), tags, lib, u.CanRead, u.Admin, filter, start, size)
			if err != nil {
				obs.Fail(w, err, "无法加载合集", 500)
				return
			}
			obs.Note(r.Context(), obs.Elapsed("query_ms", started), slog.Int("items", len(items)))
			writeJSON(w, r, map[string]any{"items": items, "total": total}, true)
			return
		}
		row, ids, total, ok := store.ManualMembers(lib, id, u.CanRead, u.Admin, start, size)
		if !ok {
			http.NotFound(w, r)
			return
		}
		cards, err := tags.SeriesCards(r.Context(), lib, ids, u.ID, u.CanRead)
		if err != nil {
			obs.Fail(w, err, "无法加载合集", 500)
			return
		}
		labels, err := tags.ManualTags(r.Context(), lib, u.CanRead, row.Books)
		if err != nil {
			obs.Fail(w, err, "无法加载合集标签", 500)
			return
		}
		result := map[string]any{"tags": labels, "id": id, "name": row.Name, "items": cards, "total": total}
		if u.Admin {
			result["revision"] = row.Revision
			result["books"] = row.Books
		}
		obs.Note(r.Context(), obs.Elapsed("query_ms", started), slog.Int("items", len(cards)))
		writeJSON(w, r, result, true)
	}
	mux.HandleFunc("GET /api/manual-series", read)
	mux.HandleFunc("GET /api/manual-series/{id}", read)
	change := func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			ID       string   `json:"id"`
			Revision int64    `json:"revision"`
			Name     string   `json:"name"`
			Books    []string `json:"books"`
		}
		remove := r.Method == http.MethodDelete
		if remove {
			input.ID = r.PathValue("id")
			input.Revision, _ = strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
		} else if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&input) != nil {
			http.Error(w, "无效合集", 400)
			return
		}
		row := catalog.ReadList{Revision: input.Revision, Name: input.Name, Books: input.Books}
		if input.ID != "" {
			n, err := strconv.ParseInt(strings.TrimPrefix(input.ID, "m"), 10, 64)
			if err != nil || n < 1 || "m"+strconv.FormatInt(n, 10) != input.ID || input.Revision < 1 {
				http.Error(w, "无效合集版本", 400)
				return
			}
			row.ID = n
		} else if input.Revision != 0 {
			http.Error(w, "无效合集版本", 400)
			return
		}
		started := time.Now()
		id, err := store.ChangeManualSeries(tags, row, remove)
		obs.Note(r.Context(), obs.Elapsed("save_ms", started), slog.Int("items", len(row.Books)))
		switch {
		case errors.Is(err, catalog.ErrInvalidList):
			http.Error(w, "请填写合集名称并选择有效且不重复的作品", 400)
		case errors.Is(err, catalog.ErrStaleList):
			http.Error(w, "合集已变更，请重新加载", 409)
		case err != nil:
			obs.Fail(w, err, "无法保存合集", 500)
		case remove:
			w.WriteHeader(204)
		default:
			writeJSON(w, r, map[string]string{"id": id}, true)
		}
	}
	mux.HandleFunc("POST /api/manual-series", change)
	mux.HandleFunc("DELETE /api/manual-series/{id}", change)
}
