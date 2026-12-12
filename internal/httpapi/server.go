package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"mangagopher/internal/access"
	"mangagopher/internal/archive"
	"mangagopher/internal/catalog"
	"mangagopher/internal/reader"
	"mangagopher/internal/scan"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func Handler(lib *catalog.Library, tags *catalog.Tags, accounts *access.Accounts, progress *reader.Progress, lists *catalog.ReadLists, collections *catalog.Collections, jobs *scan.Jobs, covers *reader.Covers) http.Handler {
	mux := http.NewServeMux()
	registerShelf(mux, lib, tags)
	registerMihonBrowserLinks(mux)
	registerMihonSeries(mux, lib, tags)
	registerMihonReadLists(mux, lib, tags, lists)
	registerOPDS(mux, lib, tags)
	registerOPDSGroups(mux, lib, lists, collections)
	registerOPDSSearch(mux, lib, tags, lists, collections)
	registerGroupSearch(mux, lib, lists, collections)
	registerReadLists(mux, lists, lib)
	registerCollections(mux, collections, lib)
	registerCovers(mux, lib, covers)
	registerSeriesCover(mux, lib, tags, covers)
	mux.HandleFunc("GET /api/readers", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", 403)
			return
		}
		users, err := accounts.Readers()
		if err != nil {
			http.Error(w, "无法读取账号", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(users)
	})
	mux.HandleFunc("PUT /api/readers/{user}/download", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
		var allowed *bool
		if err != nil || id < 1 || json.NewDecoder(http.MaxBytesReader(w, r.Body, 64)).Decode(&allowed) != nil || allowed == nil {
			http.Error(w, "无效权限", 400)
			return
		}
		err = accounts.SetDownload(id, *allowed)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "无法保存下载权限", 500)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /api/readers/{user}/password", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
		var body struct{ Replacement string }
		if err != nil || id < 1 || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
			http.Error(w, "无效请求", 400)
			return
		}
		err = accounts.ResetReaderPassword(id, body.Replacement)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, access.ErrPasswordLength):
			http.Error(w, err.Error(), 400)
		case errors.Is(err, access.ErrPasswordChange):
			http.Error(w, "密码已更改，请重试", 409)
		case err != nil:
			http.Error(w, "无法重置密码", 500)
		default:
			w.WriteHeader(204)
		}
	})
	mux.HandleFunc("PUT /api/readers/{user}/libraries/{library}", func(w http.ResponseWriter, r *http.Request) {
		uid, e1 := strconv.ParseInt(r.PathValue("user"), 10, 64)
		id, e2 := strconv.ParseInt(r.PathValue("library"), 10, 64)
		var allowed *bool
		if e1 != nil || e2 != nil || json.NewDecoder(http.MaxBytesReader(w, r.Body, 256)).Decode(&allowed) != nil || allowed == nil {
			http.Error(w, "无效权限", 400)
			return
		}
		sources, err := lib.Sources()
		if err != nil {
			http.Error(w, "无法读取书库", 500)
			return
		}
		for _, source := range sources {
			if source.ID == id {
				if err := accounts.SetPermission(uid, id, *allowed); err != nil {
					http.Error(w, "无法保存权限", 400)
					return
				}
				w.WriteHeader(204)
				return
			}
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("GET /api/library/version", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(struct {
			Version string `json:"version"`
		}{lib.Version()})
	})
	mux.HandleFunc("GET /api/filesystem", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", http.StatusForbidden)
			return
		}
		prefix := strings.TrimSpace(r.URL.Query().Get("prefix"))
		if prefix == "" || !strings.HasPrefix(prefix, "/") {
			prefix = "/"
		}
		var dir, base string
		if strings.HasSuffix(prefix, "/") {
			dir = filepath.Clean(prefix)
			base = ""
		} else {
			dir = filepath.Dir(prefix)
			base = strings.ToLower(filepath.Base(prefix))
		}
		entries, err := os.ReadDir(dir)
		dirs := make([]string, 0, 16)
		if err == nil {
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				name := entry.Name()
				if strings.HasPrefix(name, ".") && !strings.HasPrefix(base, ".") {
					continue
				}
				if base != "" && !strings.HasPrefix(strings.ToLower(name), base) {
					continue
				}
				dirs = append(dirs, filepath.Join(dir, name))
				if len(dirs) >= 50 {
					break
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(dirs)
	})
	mux.HandleFunc("GET /api/libraries", func(w http.ResponseWriter, r *http.Request) {
		sources, err := lib.Sources()
		if err != nil {
			http.Error(w, "无法读取书库", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		visible := sources[:0]
		for _, source := range sources {
			if currentUser(r).CanRead(source.ID) {
				visible = append(visible, source)
			}
		}
		json.NewEncoder(w).Encode(visible)
	})
	offline := func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", http.StatusForbidden)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "无效书库", http.StatusBadRequest)
			return
		}
		var preview catalog.OfflinePreview
		if r.Method == http.MethodPost {
			var expected string
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128)).Decode(&expected) != nil || len(expected) != 64 {
				http.Error(w, "无效的离线卷册确认信息", 400)
				return
			}
			preview.Count, err = lib.ClearOfflineVolumes(r.Context(), id, expected, lists.RemoveOfflineMembers, progress.RemoveOfflineProgress, covers.RemoveOfflineCovers)
		} else {
			preview, err = lib.PreviewOfflineVolumes(r.Context(), id)
		}
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, catalog.ErrOfflineLibrary), errors.Is(err, catalog.ErrOfflineCandidatesChanged):
			http.Error(w, err.Error(), http.StatusConflict)
		case err != nil:
			http.Error(w, "无法检查离线卷册", http.StatusInternalServerError)
		default:
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(preview)
		}
	}
	mux.HandleFunc("GET /api/libraries/{id}/offline", offline)
	mux.HandleFunc("POST /api/libraries/{id}/offline", offline)
	mux.HandleFunc("POST /api/libraries/{id}/import", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "无效书库", 400)
			return
		}
		query := r.URL.Query()
		body := http.MaxBytesReader(w, r.Body, 2<<30)
		var book catalog.Book
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			var input struct {
				Source, Mode, DestinationName string
			}
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input) != nil {
				http.Error(w, "无效服务器文件路径", 400)
				return
			}
			ref := catalog.SeriesRef{LibraryID: id, Series: query.Get("series")}
			switch input.Mode {
			case "move":
				book, err = lib.MoveServerVolume(r.Context(), ref, input.Source, input.DestinationName)
			case "hardlink":
				book, err = lib.LinkServerVolume(r.Context(), ref, input.Source, input.DestinationName)
			case "", "copy":
				book, err = lib.CopyServerVolume(r.Context(), ref, input.Source, input.DestinationName)
			default:
				http.Error(w, "无效导入方式", 400)
				return
			}
		} else if query.Has("series") {
			book, err = lib.ImportSeriesVolume(r.Context(), catalog.SeriesRef{LibraryID: id, Series: query.Get("series")}, query.Get("name"), body)
		} else {
			book, err = lib.ImportVolume(r.Context(), id, query.Get("name"), body)
		}
		var limit *http.MaxBytesError
		switch {
		case errors.Is(err, os.ErrExist):
			http.Error(w, "书库已有同名文件", 409)
		case errors.Is(err, catalog.ErrImportSeriesDirectory), errors.Is(err, catalog.ErrHardlinkFilesystem):
			http.Error(w, err.Error(), 409)
		case errors.Is(err, catalog.ErrInvalidImport), errors.Is(err, catalog.ErrImportDestinationName):
			http.Error(w, err.Error(), 400)
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.As(err, &limit):
			http.Error(w, "文件不能超过 2 GiB", 413)
		case err != nil:
			http.Error(w, "无法导入卷册", 500)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(201)
			json.NewEncoder(w).Encode(book)
		}
	})
	mux.HandleFunc("PUT /api/libraries/{id}/scan-schedule", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", 403)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var input struct {
			ScanHours *int `json:"scanHours"`
		}
		if err != nil || id < 1 || json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input) != nil || input.ScanHours == nil {
			http.Error(w, "无效的扫描频率", 400)
			return
		}
		switch err := lib.SetLibraryScanHours(id, *input.ScanHours); {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, catalog.ErrScanHours):
			http.Error(w, err.Error(), 400)
		case err != nil:
			http.Error(w, "无法保存扫描频率", 500)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("PATCH /api/libraries/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var input struct{ Name string }
		if err != nil || json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input) != nil {
			http.Error(w, "无效书库", 400)
			return
		}
		source, err := lib.RenameLibrary(id, input.Name)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, catalog.ErrLibraryName):
			http.Error(w, err.Error(), 400)
		case errors.Is(err, catalog.ErrDuplicateLibraryName):
			http.Error(w, err.Error(), 409)
		case err != nil:
			http.Error(w, "无法保存书库名称", 500)
		default:
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(source)
		}
	})
	mux.HandleFunc("DELETE /api/libraries/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", 403)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id < 1 {
			http.NotFound(w, r)
			return
		}
		err = lib.RemoveLibrary(id, tags.RemoveLibraryData, lists.RemoveLibraryMembers,
			collections.RemoveLibraryMembers, progress.RemoveLibraryProgress, covers.RemoveLibraryCovers, accounts.RemoveLibraryPermissions)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, catalog.ErrPrimaryLibrary):
			http.Error(w, err.Error(), 409)
		case err != nil:
			http.Error(w, "无法移除书库", 500)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("POST /api/libraries", func(w http.ResponseWriter, r *http.Request) {
		var input struct{ Name, Path string }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input) != nil {
			http.Error(w, "无效书库", 400)
			return
		}
		source, err := lib.AddLibrary(input.Name, input.Path)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(source)
	})
	mux.HandleFunc("GET /api/duplicates", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", http.StatusForbidden)
			return
		}
		page, valid := parsePage(r.URL.Query().Get("page"), maxCatalogPage)
		if !valid {
			http.Error(w, "无效页码", http.StatusBadRequest)
			return
		}
		const pageSize = 24
		groups := lib.DuplicateBooks()
		sizes := []int{}
		keys := []string{}
		pages := 1
		items := [][]catalog.DuplicateBook{}
		if groupID := r.URL.Query().Get("group"); groupID != "" {
			for _, entry := range groups {
				if entry.Key != groupID {
					continue
				}
				group := entry.Members
				pages = (len(group) + pageSize - 1) / pageSize
				start := (min(page, pages) - 1) * pageSize
				items = append(items, group[start:min(start+pageSize, len(group))])
				break
			}
		} else {
			pages = max(1, (len(groups)+pageSize-1)/pageSize)
			start := (min(page, pages) - 1) * pageSize
			for _, entry := range groups[start:min(start+pageSize, len(groups))] {
				group := entry.Members
				keys = append(keys, entry.Key)
				sizes = append(sizes, len(group))
				items = append(items, group[:min(4, len(group))])
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"groups": items, "sizes": sizes, "keys": keys, "pages": pages})
	})
	mux.HandleFunc("GET /api/books/{id}", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) {
			http.NotFound(w, r)
			return
		}
		detail, err := tags.Detail(book)
		if err != nil {
			http.Error(w, "无法读取卷册详情", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(detail)
	})
	mux.HandleFunc("GET /api/books", func(w http.ResponseWriter, r *http.Request) {
		books, err := tags.Books(lib, r.URL.Query()["tag"])
		if err != nil {
			http.Error(w, "cannot load book tags", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		visible := books[:0]
		for _, book := range books {
			if currentUser(r).CanRead(book.LibraryID) {
				visible = append(visible, book)
			}
		}
		json.NewEncoder(w).Encode(visible)
	})
	saveMetadata := func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, ok := lib.Lookup(id); !ok {
			http.NotFound(w, r)
			return
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
		var book catalog.Book
		var err error
		if r.Method == http.MethodPatch {
			var changes map[string]*string
			if decoder.Decode(&changes) != nil || changes == nil {
				http.Error(w, "无效元数据", 400)
				return
			}
			book, err = lib.PatchMetadata(id, changes)
		} else {
			var edit catalog.MetadataEdit
			if decoder.Decode(&edit) != nil {
				http.Error(w, "无效元数据", 400)
				return
			}
			book, err = lib.SetMetadata(id, edit)
		}
		if err != nil {
			http.Error(w, "无法保存元数据，请检查书名", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(book)
	}
	mux.HandleFunc("PUT /api/books/{id}/metadata", saveMetadata)
	mux.HandleFunc("PATCH /api/books/{id}/metadata", saveMetadata)
	mux.HandleFunc("PATCH /api/books/{id}/tags", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, ok := lib.Lookup(id); !ok {
			http.NotFound(w, r)
			return
		}
		var changes catalog.TagChanges
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&changes); err != nil || (changes.Add == nil && changes.Remove == nil) {
			http.Error(w, "无效的标签修改", 400)
			return
		}
		if err := tags.ApplyChanges(id, changes); err != nil {
			http.Error(w, "无法保存标签", 500)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /api/books/{id}/tags", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, ok := lib.Lookup(id); !ok {
			http.NotFound(w, r)
			return
		}
		var values []string
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&values); err != nil || values == nil {
			http.Error(w, "expected tag array", 400)
			return
		}
		if err := tags.Replace(id, values); err != nil {
			http.Error(w, "cannot save tags", 500)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/library/scan", func(w http.ResponseWriter, r *http.Request) {
		var scope scan.Scope
		query := r.URL.Query()
		if query.Has("library") {
			id, err := strconv.ParseInt(query.Get("library"), 10, 64)
			if err != nil || id < 1 {
				http.Error(w, "书库编号无效", http.StatusBadRequest)
				return
			}
			sources, err := lib.Sources()
			if err != nil {
				http.Error(w, "无法读取书库", http.StatusInternalServerError)
				return
			}
			for _, source := range sources {
				if source.ID == id {
					scope = scan.Scope{LibraryID: id, LibraryName: source.Name}
					break
				}
			}
			if scope.LibraryID == 0 {
				http.Error(w, "书库不存在", http.StatusNotFound)
				return
			}
		}
		scope.Kind = scan.Kind(query.Get("kind"))
		switch scope.Kind {
		case scan.Scan, scan.DeepScan, scan.Metadata, scan.Analysis:
		default:
			http.Error(w, "无效的书库维护操作", 400)
			return
		}
		if scope.Kind != scan.Scan && scope.LibraryID == 0 {
			http.Error(w, "请选择书库", 400)
			return
		}
		id, err := jobs.Start(scope, query.Get("retryFailed") == "true")
		if errors.Is(err, scan.ErrBusy) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err != nil {
			http.Error(w, "cannot read library", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(map[string]int64{"id": id})
	})
	mux.HandleFunc("GET /api/tasks", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", 403)
			return
		}
		history, err := jobs.Recent(r.Context())
		if err != nil {
			http.Error(w, "无法读取任务记录", 500)
			return
		}
		sources, err := lib.Sources()
		if err != nil {
			http.Error(w, "无法读取书库", 500)
			return
		}
		active := make(map[int64]bool, len(sources))
		for _, source := range sources {
			active[source.ID] = true
		}
		type taskStatus struct {
			scan.Job
			LibraryRemoved bool `json:"libraryRemoved,omitempty"`
		}
		tasks := make([]taskStatus, 0, len(history))
		for _, task := range history {
			tasks = append(tasks, taskStatus{Job: task, LibraryRemoved: task.LibraryID != 0 && !active[task.LibraryID]})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(tasks)
	})
	mux.HandleFunc("GET /api/books/{id}/contents", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) || !strings.EqualFold(filepath.Ext(book.Path), ".epub") {
			http.NotFound(w, r)
			return
		}
		contents, err := archive.EPUBContents(book.Path)
		if err != nil {
			http.Error(w, "无法读取章节目录", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(contents)
	})
	mux.HandleFunc("GET /api/books/{id}/page-sizes", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) || strings.EqualFold(filepath.Ext(book.Path), ".epub") {
			http.NotFound(w, r)
			return
		}
		pages, err := archive.PageSizes(r.Context(), book.Path, book.Pages)
		if err != nil {
			http.Error(w, "无法读取页面尺寸", http.StatusInternalServerError)
			return
		}
		writePageSizes(w, r, pages)
	})
	servePage := func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		n, err := strconv.Atoi(r.PathValue("page"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) || err != nil || n < 1 || n > book.Pages {
			http.NotFound(w, r)
			return
		}
		query := r.URL.Query()
		warm := query.Get("warm") == "1"
		thumbnail := warm || query.Get("thumbnail") == "1"
		convertPNG := !thumbnail && query.Get("convert") == "png"
		ext := strings.ToLower(filepath.Ext(book.Path))
		if thumbnail && ext == ".epub" {
			http.NotFound(w, r)
			return
		}
		var stamp string
		if thumbnail || ext == ".cbz" || ext == ".zip" {
			stamp = pageStamp(book.Path)
		}
		if warm {
			w.Header().Set("Cache-Control", "private, no-store")
			if stamp != "" {
				for _, page := range []int{n, n + 1, n - 1, n + 2} {
					if page < 1 || page > book.Pages {
						continue
					}
					key := pageValidator(book, page, stamp, thumbnailVariant)
					if err := covers.WarmPreview(r.Context(), book.Path, page, key); err != nil {
						break
					}
				}
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		variant := ""
		switch {
		case thumbnail:
			variant = thumbnailVariant
		case convertPNG:
			variant = "-png-v1"
		case (ext == ".cbz" || ext == ".zip") && query.Get("quality") == "save" && !strings.HasPrefix(r.URL.Path, "/api/v1/"):
			variant = readingVariant
		}
		validator := pageValidator(book, n, stamp, variant)
		if validator != "" && r.Header.Get("If-None-Match") == validator {
			w.Header().Set("ETag", validator)
			w.Header().Set("Cache-Control", "private, no-cache")
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if variant == readingVariant {
			data, err := covers.ReadingImage(r.Context(), book.Path, n, validator)
			if r.Context().Err() != nil {
				return
			}
			if err == nil && data != nil {
				serveImage(w, r, data, validator)
				return
			}
			if err != nil {
				// A transient decode failure should not pin the fallback in a client cache.
				validator = ""
				w.Header().Set("Cache-Control", "private, no-store")
			}
		}
		if thumbnail {
			data, err := covers.Preview(r.Context(), book.Path, n, validator)
			if err != nil {
				http.Error(w, "cannot render page thumbnail", http.StatusInternalServerError)
				return
			}
			serveImage(w, r, data, validator)
			return
		}
		stream, kind, err := archive.OpenPage(r.Context(), book.Path, n)
		if errors.Is(err, archive.ErrPageMissing) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "cannot open page", 500)
			return
		}
		defer stream.Close()
		var body io.Reader = stream
		if convertPNG && kind != "image/png" {
			const maxEncodedPage = 32 << 20
			data, err := io.ReadAll(io.LimitReader(stream, maxEncodedPage+1))
			if err != nil || len(data) > maxEncodedPage {
				http.Error(w, "cannot read image for conversion", http.StatusUnprocessableEntity)
				return
			}
			size, _, err := image.DecodeConfig(bytes.NewReader(data))
			if err != nil || size.Width < 1 || size.Height < 1 || int64(size.Width) > 32000000/int64(size.Height) {
				http.Error(w, "cannot convert page image", http.StatusUnprocessableEntity)
				return
			}
			bitmap, _, err := image.Decode(bytes.NewReader(data))
			if err != nil {
				http.Error(w, "cannot decode page image", http.StatusUnprocessableEntity)
				return
			}
			var converted bytes.Buffer
			if err := png.Encode(&converted, bitmap); err != nil {
				http.Error(w, "cannot encode page image", http.StatusInternalServerError)
				return
			}
			body, kind = &converted, "image/png"
		}

		if validator != "" {
			w.Header().Set("ETag", validator)
			w.Header().Set("Cache-Control", "private, no-cache")
		}
		w.Header().Set("Content-Type", kind)
		io.Copy(w, body)
	}
	mux.HandleFunc("GET /api/books/{id}/pages/{page}", servePage)
	registerMihonPages(mux, lib, servePage)
	mux.HandleFunc("GET /api/books/{id}/file", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) {
			http.NotFound(w, r)
			return
		}
		if !currentUser(r).Download {
			http.Error(w, "没有原文件下载权限", 403)
			return
		}
		w.Header().Set("Content-Type", archive.BookMediaType(book.Source))
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(book.Path)}))
		http.ServeFile(w, r, book.Path)
	})
	mux.Handle("GET /", staticFiles(http.Dir("web/dist")))
	return withAccounts(mux, accounts, progress, lib)
}

func pageStamp(path string) string {
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		return archive.FileVersion(info)
	}
	return ""
}

func serveImage(w http.ResponseWriter, r *http.Request, data []byte, validator string) {
	w.Header().Set("Cache-Control", "private, no-cache")
	if validator != "" {
		w.Header().Set("ETag", validator)
	}
	w.Header().Set("Content-Type", http.DetectContentType(data))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

const (
	thumbnailVariant = "-thumbnail-v1"
	readingVariant   = "-reading-v1"
)

func pageValidator(book catalog.Book, n int, stamp, suffix string) string {
	if stamp == "" {
		return ""
	}
	return fmt.Sprintf(`W/"%s-%d-%d-%s%s"`, book.ID, archive.AnalysisVersion(book.Path), n, stamp, suffix)
}
