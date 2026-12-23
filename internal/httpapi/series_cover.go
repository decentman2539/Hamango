package httpapi

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
)

func registerSeriesCover(mux routes, lib *catalog.Library, store *catalog.Tags, covers *reader.Covers) {
	serve := func(w http.ResponseWriter, r *http.Request, ref catalog.SeriesRef, candidates bool) {
		if !currentUser(r).CanRead(ref.LibraryID) || !lib.SeriesLookup()(ref) {
			http.NotFound(w, r)
			return
		}
		if candidates {
			serveSeriesArtworkCandidate(w, r, store, ref)
			return
		}
		if r.Method == http.MethodPost {
			if !currentUser(r).Admin {
				http.Error(w, "需要管理员权限", 403)
				return
			}
			data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 10<<20))
			if err != nil {
				var limit *http.MaxBytesError
				if errors.As(err, &limit) {
					http.Error(w, "封面图片不能超过 10 MB", 413)
					return
				}
				http.Error(w, "无法读取封面图片", 400)
				return
			}
			thumbnail, err := covers.UploadThumbnail(r.Context(), data)
			if err == nil {
				err = store.SetSeriesArtwork(r.Context(), ref, thumbnail)
			}
			switch {
			case errors.Is(err, reader.ErrInvalidCover):
				http.Error(w, err.Error(), 400)
			case errors.Is(err, sql.ErrNoRows):
				http.NotFound(w, r)
			case err != nil:
				obs.Fail(w, err, "无法保存封面", 500)
			default:
				w.WriteHeader(204)
			}
			return
		}
		if err := covers.AcquirePreview(r.Context()); err != nil {
			return
		}
		defer covers.ReleasePreview()
		thumbnail, err := store.SeriesArtwork(r.Context(), ref)
		if err != nil {
			obs.Fail(w, err, "无法读取封面", 500)
			return
		}
		if len(thumbnail) == 0 {
			id, err := store.SeriesCoverID(r.Context(), ref)
			if errors.Is(err, sql.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			if err != nil {
				obs.Fail(w, err, "无法读取封面", 500)
				return
			}
			if r.PathValue("id") != "" && r.URL.Query().Get("size") != "card" {
				w.Header().Set("Cache-Control", "private, no-store")
				http.Redirect(w, r, "/api/books/"+id+"/cover", http.StatusTemporaryRedirect)
				return
			}
			book, ok := lib.Lookup(id)
			if !ok || book.LibraryID != ref.LibraryID {
				http.NotFound(w, r)
				return
			}
			thumbnail, err = bookCover(r, covers, book)
			if err != nil {
				obs.Fail(w, err, "无法读取封面", 500)
				return
			}
		} else if r.URL.Query().Get("size") == "card" {
			thumbnail = covers.ArtworkCard(r.Context(), thumbnail)
		}
		writeCover(w, r, thumbnail)
	}
	mux.HandleFunc("GET /api/v1/series/{id}/thumbnail", func(w http.ResponseWriter, r *http.Request) {
		ref, ok := mihonSeriesRef(r.PathValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		serve(w, r, ref, false)
	})
	handler := func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		library := query.Get("library")
		if !catalog.ValidLibraryID(library) || query.Get("series") == "" {
			http.Error(w, "需要指定书库和系列", 400)
			return
		}
		ref := catalog.SeriesRef{LibraryID: library, Series: query.Get("series")}
		serve(w, r, ref, r.URL.Path != "/api/series/cover")
	}
	mux.HandleFunc("GET /api/series/cover", handler)
	mux.HandleFunc("POST /api/series/cover", handler)
	mux.HandleFunc("GET /api/series/cover-candidates", handler)
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		mux.HandleFunc(method+" /api/series/cover-candidates/{candidate}", handler)
	}
}

func serveSeriesArtworkCandidate(w http.ResponseWriter, r *http.Request, store *catalog.Tags, ref catalog.SeriesRef) {
	if !currentUser(r).Admin {
		http.Error(w, "需要管理员权限", 403)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if r.PathValue("candidate") == "" {
		items, err := store.SeriesArtworkCandidates(r.Context(), ref)
		if err != nil {
			obs.Fail(w, err, "无法读取封面", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, items)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("candidate"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	var image []byte
	switch r.Method {
	case http.MethodPut, http.MethodDelete:
		err = store.ChangeSeriesArtwork(r.Context(), ref, id, r.Method == http.MethodDelete)
	default:
		image, err = store.SeriesArtworkImage(r.Context(), ref, id)
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		http.NotFound(w, r)
	case err != nil:
		obs.Fail(w, err, "无法访问封面", 500)
	case image != nil:
		w.Header().Set("Content-Type", "image/jpeg")
		http.ServeContent(w, r, "cover.jpg", time.Time{}, bytes.NewReader(image))
	default:
		w.WriteHeader(204)
	}
}
