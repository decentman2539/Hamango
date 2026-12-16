package httpapi

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"mangagopher/internal/access"
	"mangagopher/internal/catalog"
	obs "mangagopher/internal/observability"
)

func registerSeriesFavorites(mux routes, accounts *access.Accounts, lib *catalog.Library, tags *catalog.Tags, collections *catalog.Collections) {
	const path = "/api/me/series-favorites"
	handler := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		user, err := requestUser(accounts, r)
		if err != nil {
			http.Error(w, "请登录", 401)
			return
		}
		service := catalog.SeriesFavorites{Library: lib, Tags: tags, Collections: collections, CanRead: user.CanRead, User: user.ID}
		q := r.URL.Query()
		start := time.Now()
		if r.URL.Path == path {
			page, valid := catalogPage(q)
			if !valid {
				http.Error(w, "无效页码", 400)
				return
			}
			filter, ok := collectionSearch(w, r, tags)
			if !ok {
				return
			}
			items, total, err := service.Page(r.Context(), filter, (page-1)*24, 24)
			obs.Note(r.Context(), obs.Elapsed("query_ms", start), slog.Int("items", len(items)))
			if err != nil {
				obs.Fail(w, err, "无法读取系列收藏", 500)
				return
			}
			writeJSON(w, r, map[string]any{"items": items, "total": total}, true)
			return
		}
		target := catalog.SeriesTarget{ID: q.Get("id")}
		if q.Has("libraryId") || q.Has("series") {
			if q.Has("id") || !catalog.ValidLibraryID(q.Get("libraryId")) || q.Get("series") == "" {
				http.Error(w, "无效系列", 400)
				return
			}
			target.Folder = &catalog.SeriesRef{LibraryID: q.Get("libraryId"), Series: q.Get("series")}
		} else if target.ID == "" || collections == nil {
			http.Error(w, "无效合集", 400)
			return
		}
		var enabled *bool
		if r.Method == http.MethodPut || r.Method == http.MethodDelete {
			v := r.Method == http.MethodPut
			enabled = &v
		}
		favorite, err := service.Favorite(r.Context(), target, enabled)
		obs.Note(r.Context(), obs.Elapsed("query_ms", start))
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case err != nil:
			obs.Fail(w, err, "无法处理系列收藏", 500)
		case enabled != nil:
			w.WriteHeader(204)
		default:
			writeJSON(w, r, map[string]bool{"favorite": favorite}, true)
		}
	}
	mux.HandleFunc("GET "+path, handler)
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		mux.HandleFunc(method+" "+path+"/item", handler)
	}
}
