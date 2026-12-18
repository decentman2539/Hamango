package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"mangagopher/internal/catalog"
	obs "mangagopher/internal/observability"
)

func registerAdPages(mux routes, lib *catalog.Library, tags *catalog.Tags) {
	mux.HandleFunc("GET /api/books/{id}/ad-suggestions", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", 403)
			return
		}
		b, ok := lib.Lookup(r.PathValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		started := time.Now()
		pages, err := tags.AdSuggestions(r.Context(), b)
		obs.Note(r.Context(), slog.String("book_id", b.ID), slog.Int("items", len(pages)), obs.Elapsed("query_ms", started))
		if err != nil {
			obs.Fail(w, err, "无法读取相似广告页", 500)
			return
		}
		writeJSON(w, r, struct {
			FileVersion string `json:"fileVersion"`
			Pages       []int  `json:"pages"`
		}{b.FileVersion(), pages}, false)
	})
	mux.HandleFunc("PUT /api/books/{id}/ad-pages", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		id := book.ID
		var input struct {
			FileVersion string `json:"fileVersion"`
			Previous    []int  `json:"previous"`
			Pages       []int  `json:"pages"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || input.FileVersion == "" || input.Previous == nil || input.Pages == nil {
			http.Error(w, "广告页标记无效", 400)
			return
		}
		started := time.Now()
		err := lib.SetAdPages(r.Context(), id, input.FileVersion, input.Previous, input.Pages)
		obs.Note(r.Context(), slog.String("book_id", id), slog.Int("items", len(input.Pages)), obs.Elapsed("save_ms", started))
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, catalog.ErrAdPages):
			http.Error(w, err.Error(), 400)
		case errors.Is(err, catalog.ErrAdConflict):
			http.Error(w, err.Error(), 409)
		case err != nil:
			obs.Fail(w, err, "无法保存广告页", 500)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
}
