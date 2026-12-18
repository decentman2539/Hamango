package httpapi

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mangagopher/internal/catalog"
	obs "mangagopher/internal/observability"
)

func registerBookNavigation(mux routes, lib *catalog.Library, store *catalog.Tags) {
	const size = 24
	read := func(w http.ResponseWriter, r *http.Request) {
		user := currentUser(r)
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !user.CanRead(book.LibraryID) {
			http.NotFound(w, r)
			return
		}
		page, valid := catalogPage(r.URL.Query())
		if !valid {
			http.Error(w, "无效页码", 400)
			return
		}
		offset := (page - 1) * size
		started := time.Now()
		obs.Note(r.Context(), slog.String("book_id", book.ID), slog.String("library_id", book.LibraryID))
		if r.URL.Path == "/api/books/"+book.ID+"/editions" {
			result, err := store.Editions(r.Context(), lib, book.ID, user.ID, user.CanRead, offset, size)
			obs.Note(r.Context(), obs.Elapsed("query_ms", started), slog.Int("items", len(result.Items)))
			switch {
			case errors.Is(err, sql.ErrNoRows):
				http.NotFound(w, r)
			case err != nil:
				obs.Fail(w, err, "无法读取卷册版本", 500)
			default:
				writeJSON(w, r, result, true)
			}
			return
		}
		type entry struct {
			Number    int    `json:"number"`
			URL       string `json:"url"`
			Thumbnail string `json:"thumbnail,omitempty"`
		}
		numbers, total := book.BodyPages(offset, size)
		items := make([]entry, len(numbers))
		epub := strings.EqualFold(filepath.Ext(book.Path), ".epub")
		for i, n := range numbers {
			path := "/api/books/" + book.ID + "/pages/" + strconv.Itoa(n)
			items[i] = entry{Number: n, URL: path}
			if !epub {
				items[i].Thumbnail = path + "?thumbnail=1"
			}
		}
		obs.Note(r.Context(), obs.Elapsed("query_ms", started), slog.Int("items", len(items)))
		writeJSON(w, r, map[string]any{"items": items, "total": total, "fileVersion": book.FileVersion()}, true)
	}
	mux.HandleFunc("GET /api/books/{id}/pages", read)
	mux.HandleFunc("GET /api/books/{id}/editions", read)
}
