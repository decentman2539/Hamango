package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"hamango/internal/access"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
)

func registerManagement(mux routes, lib *catalog.Library, accounts *access.Accounts) {
	mux.HandleFunc("GET /api/readers/{user}", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", 403)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
		if err != nil || id < 1 {
			http.Error(w, "无效读者编号", 400)
			return
		}
		user, err := accounts.Reader(id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case err != nil:
			obs.Fail(w, err, "无法读取账号", 500)
		default:
			writeJSON(w, r, user, false)
		}
	})
	mux.HandleFunc("GET /api/libraries/{id}", func(w http.ResponseWriter, r *http.Request) {
		source, ok := visibleSource(w, r, lib)
		if ok {
			writeJSON(w, r, source, false)
		}
	})
	mux.HandleFunc("GET /api/libraries/{id}/removed", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", 403)
			return
		}
		source, ok := visibleSource(w, r, lib)
		if !ok {
			return
		}
		removed, err := lib.RemovedBooks(r.Context(), source.ID)
		if err != nil {
			obs.Fail(w, err, "无法读取已移出的漫画", 500)
			return
		}
		writeJSON(w, r, removed, true)
	})
	// Writes under the protected library router already require an administrator.
	mux.HandleFunc("POST /api/books/removal-preview", removalHandler(lib, true))
	mux.HandleFunc("POST /api/books/remove", removalHandler(lib, false))
	mux.HandleFunc("DELETE /api/books/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		start := time.Now()
		err := lib.RemoveBook(r.Context(), id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case err != nil:
			obs.Fail(w, err, "无法移出漫画", 500)
		default:
			obs.Event(r.Context(), "book.remove", start, nil, slog.String("book_id", id))
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("POST /api/books/{id}/restore", func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		book, err := lib.RestoreBook(r.Context(), r.PathValue("id"))
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, catalog.ErrRestoreBook):
			http.Error(w, catalog.ErrRestoreBook.Error(), 409)
		case err != nil:
			obs.Fail(w, err, "无法恢复漫画", 500)
		default:
			obs.Event(r.Context(), "book.restore", start, nil, slog.String("book_id", book.ID), slog.String("library_id", book.LibraryID))
			writeJSON(w, r, book, false)
		}
	})
}

func removalHandler(lib *catalog.Library, preview bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		var input struct {
			catalog.RemovalSelection
			Revision string `json:"revision"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF ||
			len(input.Books)+len(input.Series) == 0 || (!preview && input.Revision == "") {
			http.Error(w, "请指定漫画并在移出前核对选择", 400)
			return
		}
		var result catalog.VolumePreview
		var err error
		if preview {
			result, err = lib.PreviewRemoval(input.RemovalSelection)
		} else {
			result.Count, err = lib.RemoveBooks(r.Context(), input.RemovalSelection, input.Revision)
		}
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, catalog.ErrRemovalChanged):
			http.Error(w, catalog.ErrRemovalChanged.Error(), 409)
		case err != nil:
			obs.Fail(w, err, "无法处理选中的漫画", 500)
		case preview:
			writeJSON(w, r, result, false)
		default:
			obs.Event(r.Context(), "book.remove_batch", start, nil, slog.Int("books", result.Count), slog.Int("series_count", len(input.Series)))
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

func visibleSource(w http.ResponseWriter, r *http.Request, lib *catalog.Library) (catalog.Source, bool) {
	id := r.PathValue("id")
	if catalog.ValidLibraryID(id) && currentUser(r).CanRead(id) {
		sources, err := lib.Sources()
		if err != nil {
			obs.Fail(w, err, "无法读取书库", 500)
			return catalog.Source{}, false
		}
		for _, source := range sources {
			if source.ID == id {
				return source, true
			}
		}
	}
	http.NotFound(w, r)
	return catalog.Source{}, false
}
