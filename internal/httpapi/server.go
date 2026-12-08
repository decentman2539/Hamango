package httpapi

import (
	"encoding/json"
	"io"
	"mangagopher/internal/archive"
	"mangagopher/internal/catalog"
	"net/http"
	"strconv"
)

func Handler(lib *catalog.Library) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/books", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(lib.Books)
	})
	mux.HandleFunc("GET /api/books/{id}/pages/{page}", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.ByID[r.PathValue("id")]
		n, err := strconv.Atoi(r.PathValue("page"))
		if !ok || err != nil || n < 1 || n > book.Pages {
			http.NotFound(w, r)
			return
		}
		volume, err := archive.Open(book.Path)
		if err != nil {
			http.Error(w, "cannot open book", 500)
			return
		}
		defer volume.Close()
		if n > len(volume.Pages) {
			http.NotFound(w, r)
			return
		}
		page := volume.Pages[n-1]
		stream, err := page.Open()
		if err != nil {
			http.Error(w, "cannot open page", 500)
			return
		}
		defer stream.Close()
		w.Header().Set("Content-Type", archive.ImageType(page.Name))
		io.Copy(w, stream)
	})
	mux.Handle("GET /", http.FileServer(http.Dir("web")))
	return mux
}
