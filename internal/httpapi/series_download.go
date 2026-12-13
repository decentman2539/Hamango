package httpapi

import (
	"archive/zip"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"mangagopher/internal/catalog"
	obs "mangagopher/internal/observability"
)

func registerSeriesDownload(mux routes, lib *catalog.Library, store *catalog.Tags) {
	mux.HandleFunc("GET /api/series/file", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		library := query.Get("library")
		series := query.Get("series")
		if !catalog.ValidLibraryID(library) || series == "" {
			http.Error(w, "需要指定书库和系列", 400)
			return
		}
		account := currentUser(r)
		if !account.CanRead(library) {
			http.NotFound(w, r)
			return
		}
		if !account.Download {
			http.Error(w, "没有原文件下载权限", 403)
			return
		}
		ids, err := store.SeriesVolumeIDs(r.Context(), catalog.SeriesRef{LibraryID: library, Series: series})
		if err != nil {
			obs.Fail(w, err, "无法读取系列卷册", 500)
			return
		}
		if len(ids) == 0 {
			http.NotFound(w, r)
			return
		}
		paths := make([]string, 0, len(ids))
		for _, id := range ids {
			book, ok := lib.Lookup(id)
			if !ok || book.LibraryID != library || book.Series != series {
				http.Error(w, "书目已更新，请重试", 409)
				return
			}
			info, err := os.Stat(book.Path)
			if err != nil || !info.Mode().IsRegular() {
				http.Error(w, "系列中有卷册无法读取", 409)
				return
			}
			paths = append(paths, book.Path)
		}
		name := strings.NewReplacer("/", "_", "\\", "_", "\r", "_", "\n", "_").Replace(series)
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".zip"}))
		if r.Method == http.MethodHead {
			return
		}
		w.WriteHeader(http.StatusOK)
		if err := writeSeriesZIP(w, paths); err != nil {
			obs.Failed(w, err, "series.stream")
			panic(http.ErrAbortHandler)
		}
	})
}

func writeSeriesZIP(w io.Writer, paths []string) error {
	archive := zip.NewWriter(w)
	used := make(map[string]bool, len(paths))
	for i, path := range paths {
		name := strings.ReplaceAll(filepath.Base(path), "\\", "_")
		if used[strings.ToLower(name)] {
			name = fmt.Sprintf("%d/%s", i+1, name)
		}
		used[strings.ToLower(name)] = true
		if err := writeSeriesVolume(archive, path, name); err != nil {
			return err
		}
	}
	return archive.Close()
}

func writeSeriesVolume(archive *zip.Writer, path, name string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	entry, err := archive.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	if err != nil {
		return err
	}
	_, err = io.Copy(entry, file)
	return err
}
