package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hamango/internal/catalog"
	"hamango/internal/crosspage"
	obs "hamango/internal/observability"
)

func registerCrossPages(mux routes, lib *catalog.Library) {
	lookup := func(w http.ResponseWriter, r *http.Request) (catalog.Book, bool) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) || strings.EqualFold(filepath.Ext(book.Path), ".epub") {
			http.NotFound(w, r)
			return catalog.Book{}, false
		}
		return book, true
	}
	mux.HandleFunc("GET /api/books/{id}/cross-pages", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lookup(w, r)
		if !ok {
			return
		}
		pages, err := lib.CrossPages(book.ID, book.FileVersion())
		if err != nil {
			obs.Fail(w, err, "无法读取跨页组", 500)
			return
		}
		writeJSON(w, r, struct {
			FileVersion string              `json:"fileVersion"`
			Items       []catalog.CrossPage `json:"items"`
		}{book.FileVersion(), pages}, true)
	})
	mux.HandleFunc("POST /api/books/{id}/cross-pages/detect", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", http.StatusForbidden)
			return
		}
		book, ok := lookup(w, r)
		if !ok {
			return
		}
		started := time.Now()
		skips := make(map[int]bool)
		for _, page := range book.AdPages() {
			skips[page] = true
		}
		candidates, err := crosspage.Detect(r.Context(), book.Path, book.Pages, skips)
		obs.Note(r.Context(), obs.Elapsed("cross_page_ms", started), slog.Int("candidates", len(candidates)), slog.Int("pages", book.Pages))
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			obs.Fail(w, err, "无法识别跨页", 500)
			return
		}
		writeJSON(w, r, struct {
			FileVersion string                `json:"fileVersion"`
			Items       []crosspage.Candidate `json:"items"`
		}{book.FileVersion(), candidates}, true)
	})
	mux.HandleFunc("PUT /api/books/{id}/cross-pages", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", http.StatusForbidden)
			return
		}
		book, ok := lookup(w, r)
		if !ok {
			return
		}
		var input catalog.CrossPage
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "无效跨页参数", 400)
			return
		}
		if input.FileVersion != book.FileVersion() {
			http.Error(w, "漫画文件已变化，请重新识别", http.StatusConflict)
			return
		}
		if input.FirstPage < 1 || input.SecondPage != input.FirstPage+1 || input.SecondPage > book.Pages {
			http.Error(w, "无效跨页参数", http.StatusBadRequest)
			return
		}
		input.BookID = book.ID
		if err := lib.SaveCrossPage(input); err != nil {
			if strings.Contains(err.Error(), "invalid") {
				http.Error(w, "无效跨页参数", 400)
				return
			}
			obs.Fail(w, err, "无法保存跨页组", 500)
			return
		}
		obs.Event(r.Context(), "cross_page.confirm", time.Now(), nil, slog.Int("first_page", input.FirstPage), slog.Int("second_page", input.SecondPage))
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /api/books/{id}/cross-pages/{first}/{second}", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", http.StatusForbidden)
			return
		}
		book, ok := lookup(w, r)
		if !ok {
			return
		}
		first, err1 := strconv.Atoi(r.PathValue("first"))
		second, err2 := strconv.Atoi(r.PathValue("second"))
		version := r.URL.Query().Get("v")
		if err1 != nil || err2 != nil || first < 1 || second != first+1 || second > book.Pages || version == "" {
			http.Error(w, "无效跨页参数", 400)
			return
		}
		if version != book.FileVersion() {
			http.Error(w, "漫画文件已变化，请重新读取", http.StatusConflict)
			return
		}
		if err := lib.DeleteCrossPage(book.ID, version, first, second); err != nil {
			obs.Fail(w, err, "无法删除跨页组", 500)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/books/{id}/cross-pages/{first}/{second}", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lookup(w, r)
		if !ok {
			return
		}
		first, err1 := strconv.Atoi(r.PathValue("first"))
		second, err2 := strconv.Atoi(r.PathValue("second"))
		version := r.URL.Query().Get("v")
		if err1 != nil || err2 != nil || first < 1 || second != first+1 || second > book.Pages || version == "" {
			http.Error(w, "无效跨页参数", 400)
			return
		}
		if version != book.FileVersion() {
			http.Error(w, "漫画文件已变化，请重新读取", http.StatusConflict)
			return
		}
		pages, err := lib.CrossPages(book.ID, version)
		if err != nil {
			obs.Fail(w, err, "无法读取跨页组", 500)
			return
		}
		var selected *catalog.CrossPage
		for i := range pages {
			if pages[i].FirstPage == first && pages[i].SecondPage == second {
				selected = &pages[i]
				break
			}
		}
		if selected == nil {
			http.NotFound(w, r)
			return
		}
		etag := fmt.Sprintf(`"cross-%s-%d-%d-%s-%d-%d-%d-%d"`, version, first, second, selected.Direction, selected.LeftCrop, selected.RightCrop, selected.OffsetY, selected.Gap)
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "private, no-cache")
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		started := time.Now()
		data, err := crosspage.Render(r.Context(), book.Path, crosspage.Candidate{FirstPage: selected.FirstPage, SecondPage: selected.SecondPage, Direction: selected.Direction, LeftCrop: selected.LeftCrop, RightCrop: selected.RightCrop, OffsetY: selected.OffsetY, Gap: selected.Gap, Confidence: selected.Confidence})
		obs.Note(r.Context(), obs.Elapsed("cross_page_render_ms", started), slog.Int("first_page", first), slog.Int("second_page", second), slog.Int("bytes", len(data)))
		if err != nil {
			obs.Fail(w, err, "无法合成跨页", 500)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(data)
	})
}
