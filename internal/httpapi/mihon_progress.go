package httpapi

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"

	"mangagopher/internal/access"
	"mangagopher/internal/catalog"
	obs "mangagopher/internal/observability"
	"mangagopher/internal/reader"
)

func registerMihonProgress(mux routes, accounts *access.Accounts, lib *catalog.Library, progress *reader.Progress) {
	if progress == nil {
		return
	}
	handle := func(w http.ResponseWriter, r *http.Request) {
		user, err := requestUser(accounts, r)
		if err != nil {
			http.Error(w, "请登录", 401)
			return
		}
		book, found := lib.Lookup(r.PathValue("id"))
		if !found || !user.CanRead(book.LibraryID) || strings.EqualFold(filepath.Ext(book.Path), ".epub") {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodDelete {
			err = progress.Reset(user.ID, book.ID)
		} else {
			var payload struct {
				Page      int  `json:"page"`
				Completed bool `json:"completed"`
			}
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256))
			if decoder.Decode(&payload) != nil {
				http.Error(w, "无效进度", 400)
				return
			}
			if payload.Completed {
				payload.Page = book.Pages
			}
			if payload.Page < 1 || payload.Page > book.Pages {
				http.Error(w, "无效页码", 400)
				return
			}
			err = progress.Save(user.ID, book.ID, payload.Page)
		}
		if err != nil {
			obs.Fail(w, err, "无法更新进度", 500)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
	mux.HandleFunc("PATCH /api/v1/books/{id}/read-progress", handle)
	mux.HandleFunc("DELETE /api/v1/books/{id}/read-progress", handle)
}
