package httpapi

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
)

func bookCover(r *http.Request, covers *reader.Covers, book catalog.Book) ([]byte, error) {
	version := book.CoverVersion(book.FileVersion())
	if r.URL.Query().Get("size") == "card" {
		return covers.BookCard(r.Context(), book.ID, book.Path, version, book.Pages)
	}
	return covers.Image(r.Context(), book.ID, book.Path, version, book.Pages)
}

func writeCover(w http.ResponseWriter, r *http.Request, data []byte) {
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(data)))
	http.ServeContent(w, r, "cover.jpg", time.Time{}, bytes.NewReader(data))
}

func registerCovers(mux routes, lib *catalog.Library, covers *reader.Covers, checkStamp checkPageStamp) {
	candidates := func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) {
			http.NotFound(w, r)
			return
		}
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", 403)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		if r.PathValue("candidate") == "" {
			items, err := covers.Candidates(r.Context(), book.ID)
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
		case http.MethodPut:
			err = covers.SelectCandidate(r.Context(), book.ID, id)
		case http.MethodDelete:
			err = covers.DeleteCandidate(r.Context(), book.ID, id)
		default:
			image, err = covers.CandidateImage(r.Context(), book.ID, id)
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
	mux.HandleFunc("GET /api/books/{id}/cover-candidates", candidates)
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		mux.HandleFunc(method+" /api/books/{id}/cover-candidates/{candidate}", candidates)
	}

	serveCover := func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) {
			http.NotFound(w, r)
			return
		}
		obs.Note(r.Context(), slog.String("book_id", book.ID), slog.String("library_id", book.LibraryID))
		defer covers.BeginForeground(300 * time.Millisecond)()
		if err := covers.AcquirePreview(r.Context()); err != nil {
			return
		}
		defer covers.ReleasePreview()
		var data []byte
		var err error
		if r.URL.Query().Has("page") {
			if !currentUser(r).Admin {
				http.Error(w, "需要管理员权限", http.StatusForbidden)
				return
			}
			page, parseErr := strconv.Atoi(r.URL.Query().Get("page"))
			if parseErr != nil || page < 1 || page > book.Pages {
				http.Error(w, "无效页码", http.StatusBadRequest)
				return
			}
			obs.Note(r.Context(), slog.Int("page", page), slog.String("variant", "thumbnail"))
			stamp := checkStamp(r.Context(), book.Path)
			if r.Context().Err() != nil {
				return
			}
			var provisional bool
			data, provisional, err = pageThumbnail(r.Context(), covers, book, page, stamp, reader.ThumbnailVariant, false)
			if provisional {
				w.Header().Set("Cache-Control", "private, no-store")
				obs.Note(r.Context(), slog.Bool("preview_pending", true))
			}
		} else {
			data, err = bookCover(r, covers, book)
		}
		if err != nil {
			obs.Fail(w, err, "无法生成封面", 500)
			return
		}
		if !r.URL.Query().Has("page") {
			writeCover(w, r, data)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(data)
	}
	mux.HandleFunc("GET /api/books/{id}/cover", serveCover)
	mux.HandleFunc("GET /api/v1/books/{id}/thumbnail", serveCover)
	mux.HandleFunc("POST /api/books/{id}/cover", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) {
			http.NotFound(w, r)
			return
		}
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
		err = covers.Upload(r.Context(), book.ID, data)
		switch {
		case errors.Is(err, reader.ErrInvalidCover):
			http.Error(w, err.Error(), 400)
		case err != nil:
			obs.Fail(w, err, "无法保存封面", 500)
		default:
			w.WriteHeader(204)
		}
	})
	mux.HandleFunc("PUT /api/books/{id}/cover", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		var page int
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256))
		q := r.URL.Query()
		exact := q.Get("exact") == "true"
		if len(q["exact"]) > 1 || len(q["fileVersion"]) > 1 || (q.Has("exact") && !exact && q.Get("exact") != "false") {
			http.Error(w, "无效的封面参数", 400)
			return
		}
		if decoder.Decode(&page) != nil || decoder.Decode(new(any)) != io.EOF || page < 1 || page > book.Pages {
			http.Error(w, "无效页码", 400)
			return
		}
		obs.Note(r.Context(), slog.String("book_id", book.ID), slog.Int("page", page), slog.Bool("exact", exact))
		if q.Has("fileVersion") {
			current := q.Get("fileVersion") == book.FileVersion()
			if current {
				// The picker can see a replacement before the next catalog scan.
				start := time.Now()
				_, err := book.CheckedStamp()
				obs.Note(r.Context(), obs.Elapsed("file_check_ms", start))
				if r.Context().Err() != nil {
					return
				}
				current = err == nil
			}
			if !current {
				http.Error(w, "文件已更新，请刷新后重新选页", 409)
				return
			}
		}
		// Without exact, page 1 restores the automatic choice for existing clients.
		if (exact || page != 1) && book.IsAd(page) {
			http.Error(w, "广告页不能用作封面，请重新选择", 400)
			return
		}
		selectCover := covers.Select
		if exact {
			selectCover = covers.SelectPage
		}
		if err := selectCover(book.ID, page, book.Pages); err != nil {
			obs.Fail(w, err, "无法保存封面", 500)
			return
		}
		w.WriteHeader(204)
	})
}
