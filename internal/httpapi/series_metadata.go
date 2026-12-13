package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"mangagopher/internal/catalog"
	obs "mangagopher/internal/observability"
)

func registerSeriesMetadata(mux routes, lib *catalog.Library, store *catalog.Tags) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		library := r.URL.Query().Get("library")
		ref := catalog.SeriesRef{LibraryID: library, Series: r.URL.Query().Get("series")}
		if !catalog.ValidLibraryID(library) || ref.Series == "" {
			http.Error(w, "需要指定书库和系列", 400)
			return
		}
		account := currentUser(r)
		if !account.CanRead(library) {
			http.NotFound(w, r)
			return
		}
		var err error
		var metadata catalog.SeriesMetadata
		var response any = &metadata
		if r.Method == http.MethodPut {
			if !account.Admin {
				http.Error(w, "需要管理员权限", 403)
				return
			}
			if r.URL.Path == "/api/series/cover" {
				var body struct {
					BookID *string `json:"bookId"`
				}
				if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil || body.BookID == nil {
					http.Error(w, "无效的卷册", 400)
					return
				}
				err = store.SetSeriesCover(ref, *body.BookID)
				if err == nil {
					w.WriteHeader(http.StatusNoContent)
					return
				}
			} else if err = json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&metadata); err != nil {
				http.Error(w, "无效的系列资料", 400)
				return
			}
			if r.URL.Path == "/api/series/metadata" {
				err = store.SaveSeriesMetadata(ref, metadata)
				if err == nil {
					metadata, err = store.SeriesMetadata(ref)
				}
			}
		} else if r.URL.Path == "/api/series/reading" {
			response, err = store.SeriesReading(ref, account.ID)
		} else {
			metadata, err = store.SeriesMetadata(ref)
		}
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, catalog.ErrSeriesLink), errors.Is(err, catalog.ErrSeriesDirection), errors.Is(err, catalog.ErrSeriesStatus), errors.Is(err, catalog.ErrSeriesAgeRating), errors.Is(err, catalog.ErrSeriesTotalBookCount):
			http.Error(w, err.Error(), 400)
		case err != nil:
			obs.Fail(w, err, "无法访问系列资料", 500)
		default:
			w.Header().Set("Content-Type", "application/json")
			encodeJSON(w, response)
		}
	}
	mux.HandleFunc("GET /api/series/metadata", handler)
	mux.HandleFunc("GET /api/series/reading", handler)
	mux.HandleFunc("PUT /api/series/cover", handler)
	mux.HandleFunc("PUT /api/series/metadata", handler)
}
