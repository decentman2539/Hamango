package httpapi

import (
	"encoding/json"
	"net/http"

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
		data, err := covers.Image(book.ID, book.Path, book.FileVersion(), book.Pages)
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
