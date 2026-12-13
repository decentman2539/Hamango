package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"mangagopher/internal/catalog"
	"mangagopher/internal/reader"
)

func registerSeriesCover(mux *http.ServeMux, lib *catalog.Library, store *catalog.Tags, covers *reader.Covers) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		library, err := lib.ResolveLibraryID(query.Get("library"))
		ref := catalog.SeriesRef{LibraryID: library, Series: query.Get("series")}
		if err != nil || library <= 0 || ref.Series == "" {
			http.Error(w, "需要指定书库和系列", 400)
			return
		}
		if !currentUser(r).CanRead(library) || !lib.SeriesLookup()(ref) {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path != "/api/series/cover" {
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
				http.Error(w, "无法保存封面", 500)
			default:
				w.WriteHeader(204)
			}
			return
		}
		thumbnail, err := store.SeriesArtwork(r.Context(), ref)
		if err != nil {
			http.Error(w, "无法读取封面", 500)
			return
		}
		if len(thumbnail) == 0 {
			id, err := store.SeriesCoverID(r.Context(), ref)
			if errors.Is(err, sql.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			if err != nil {
				http.Error(w, "无法读取封面", 500)
				return
			}
			if query.Get("size") != "card" {
				w.Header().Set("Cache-Control", "private, no-store")
				http.Redirect(w, r, "/api/books/"+id+"/cover", http.StatusTemporaryRedirect)
				return
			}
			book, ok := lib.Lookup(id)
			if !ok || book.LibraryID != library {
				http.NotFound(w, r)
				return
			}
			thumbnail, err = covers.Image(r.Context(), id, book.Path, book.FileVersion(), book.Pages)
			if err != nil {
				http.Error(w, "无法读取封面", 500)
				return
			}
		}
		writeCover(w, r, covers, thumbnail)
	}
	mux.HandleFunc("GET /api/v1/series/{id}/thumbnail", func(w http.ResponseWriter, r *http.Request) {
		ref, ok := mihonSeriesRef(r.PathValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		request := r.Clone(r.Context())
		request.URL.Path = "/api/series/cover"
		request.URL.RawQuery = url.Values{"library": {strconv.FormatInt(ref.LibraryID, 10)}, "series": {ref.Series}}.Encode()
		handler(w, request)
	})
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
			http.Error(w, "无法读取封面", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(items)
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
		http.Error(w, "无法访问封面", 500)
	case image != nil:
		w.Header().Set("Content-Type", "image/jpeg")
		http.ServeContent(w, r, "cover.jpg", time.Time{}, bytes.NewReader(image))
	default:
		w.WriteHeader(204)
	}
}
