package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"mangagopher/internal/access"
	"mangagopher/internal/catalog"
	obs "mangagopher/internal/observability"
)

func registerMarks(mux routes, accounts *access.Accounts, lib *catalog.Library, tags *catalog.Tags, collections *catalog.Collections) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		user, err := requestUser(accounts, r)
		if err != nil {
			http.Error(w, "请登录", 401)
			return
		}
		kind, id := r.PathValue("kind"), r.PathValue("id")
		if kind != "favorite" && kind != "later" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodDelete {
			book, ok := lib.Lookup(id)
			if !ok || !user.CanRead(book.LibraryID) {
				http.NotFound(w, r)
				return
			}
			if err := lib.RemoveMark(r.Context(), user.ID, kind, id); err != nil {
				obs.Fail(w, err, "无法移出个人清单", 500)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		sources, err := readableSources(lib, user)
		if err != nil {
			obs.Fail(w, err, "无法读取书库", 500)
			return
		}
		scope := libraryScope(sources, "")
		if r.Method == http.MethodPut {
			books := []string{id}
			if id == "" {
				var input struct{ Books []string }
				decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
				if decoder.Decode(&input) != nil || len(input.Books) == 0 || decoder.Decode(new(any)) != io.EOF {
					http.Error(w, "请选择卷册", 400)
					return
				}
				books = input.Books
			}
			err = lib.AddMarks(r.Context(), user.ID, scope, kind, books)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				http.NotFound(w, r)
			case err != nil:
				obs.Fail(w, err, "无法加入个人清单", 500)
			default:
				w.WriteHeader(http.StatusNoContent)
			}
			return
		}
		query := r.URL.Query()
		page, valid := catalogPage(query)
		if !valid {
			http.Error(w, "无效页码", 400)
			return
		}
		only := query.Get("type")
		if only != "" && (kind != "favorite" || only != "book" && only != "series") {
			http.Error(w, "无效收藏类型", 400)
			return
		}
		started := time.Now()
		filter := catalog.CollectionFilter{Query: query.Get("q")}
		if kind == "favorite" && (query.Has("tag") || query.Has("excludeTag")) {
			var ok bool
			filter, ok = collectionSearch(w, r, tags)
			if !ok {
				return
			}
		}
		service := catalog.PersonalShelf{Library: lib, Tags: tags, Collections: collections, User: user.ID, CanRead: user.CanRead}
		const size = 24
		items, total, err := service.Page(r.Context(), scope, kind, only, filter, (page-1)*size, size)
		itemType := only
		if kind == "later" {
			itemType = "book"
		} else if only == "" {
			itemType = "all"
		}
		obs.Note(r.Context(), obs.Elapsed("query_ms", started), slog.String("mark_kind", kind), slog.String("item_type", itemType), slog.Int("items", len(items)))
		if err != nil {
			obs.Fail(w, err, "无法读取个人清单", 500)
			return
		}
		writeJSON(w, r, map[string]any{"items": items, "total": total}, true)
	}
	mux.HandleFunc("GET /api/me/marks/{kind}", handler)
	mux.HandleFunc("PUT /api/me/marks/{kind}", handler)
	mux.HandleFunc("PUT /api/me/marks/{kind}/{id}", handler)
	mux.HandleFunc("DELETE /api/me/marks/{kind}/{id}", handler)
}
