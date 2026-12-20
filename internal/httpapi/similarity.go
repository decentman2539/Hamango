package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
)

func registerSimilarity(mux routes, lib *catalog.Library, tags *catalog.Tags, covers *reader.Covers) {
	// Limit long-lived requests independently of the per-image decode budget.
	slots := make(chan struct{}, 2)
	mux.HandleFunc("GET /api/books/{id}/similarity", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		other := r.URL.Query()["other"]
		if len(other) != 1 || other[0] == "" || other[0] == id {
			http.Error(w, "请指定另一本卷册的 ID", 400)
			return
		}
		user := currentUser(r)
		a, okA := lib.Lookup(id)
		b, okB := lib.Lookup(other[0])
		if !okA || !okB || !user.CanRead(a.LibraryID) || !user.CanRead(b.LibraryID) {
			http.NotFound(w, r)
			return
		}
		if strings.EqualFold(filepath.Ext(a.Path), ".epub") || strings.EqualFold(filepath.Ext(b.Path), ".epub") {
			http.Error(w, "EPUB 暂不支持逐页比对", 400)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "已有卷册正在比对，请稍后再试", 429)
			return
		}
		ctx := r.Context()
		start := time.Now()
		result, err := tags.ComparePages(ctx, a, b, func(book catalog.Book, stamp string) catalog.WorkPreviews {
			return covers.IndexPreviews(book.ID, book.Path, book.CoverVersion(book.FileVersion()), stamp)
		})
		// Page numbering and access can change while we wait for slow archives.
		if err == nil {
			for _, before := range []catalog.Book{a, b} {
				current, ok := lib.Lookup(before.ID)
				if !ok || !user.CanRead(current.LibraryID) {
					http.NotFound(w, r)
					return
				}
				if current.CoverVersion(current.FileVersion()) != before.CoverVersion(before.FileVersion()) {
					err = catalog.ErrCompareChanged
					break
				}
			}
		}
		obs.Note(ctx, obs.Elapsed("compare_ms", start), slog.Int("items", result.Matched), slog.Int("failed_pages", len(result.Left.Failed)+len(result.Right.Failed)))
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, catalog.ErrCompareChanged):
			http.Error(w, err.Error(), 409)
		case errors.Is(err, catalog.ErrCompareLimit):
			http.Error(w, err.Error(), 422)
		case err != nil:
			obs.Fail(w, err, "无法比对卷册", 500)
		default:
			writeJSON(w, r, result, true)
		}
	})
}
