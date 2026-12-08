package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"

	"mangagopher/internal/catalog"
	"mangagopher/internal/reader"
)

func registerCovers(mux *http.ServeMux, lib *catalog.Library, covers *reader.Covers) {
	mux.HandleFunc("GET /api/books/{id}/cover", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) {
			http.NotFound(w, r)
			return
		}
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
			data, err = covers.Preview(r.Context(), book.Path, page)
		} else {
			data, err = covers.Image(r.Context(), book.ID, book.Path, book.FileVersion(), book.Pages)
		}
		if err != nil {
			http.Error(w, "无法生成封面", 500)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(data)
	})
	mux.HandleFunc("PUT /api/books/{id}/cover", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		var page int
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256)).Decode(&page) != nil || page < 1 || page > book.Pages {
			http.Error(w, "无效页码", 400)
			return
		}
		if err := covers.Select(book.ID, page, book.Pages); err != nil {
			http.Error(w, "无法保存封面", 500)
			return
		}
		w.WriteHeader(204)
	})
}
