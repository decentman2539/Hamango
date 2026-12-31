package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hamango/internal/access"
	"hamango/internal/archive"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
	"hamango/internal/scan"
)

type routes interface {
	HandleFunc(string, func(http.ResponseWriter, *http.Request))
}

func Handler(lib *catalog.Library, tags *catalog.Tags, accounts *access.Accounts, progress *reader.Progress, lists *catalog.ReadLists, collections *catalog.Collections, jobs *scan.Jobs, covers *reader.Covers) http.Handler {
	mux := obs.NewMux()
	registerLibraryRoutes(mux, lib, tags, accounts, progress, lists, collections, jobs, covers)
	mux.Handle("GET /", staticFiles(http.Dir("web/dist")))
	return withAccounts(mux, accounts, progress, lib, tags, collections)
}

func registerLibraryRoutes(mux routes, lib *catalog.Library, tags *catalog.Tags, accounts *access.Accounts, progress *reader.Progress, lists *catalog.ReadLists, collections *catalog.Collections, jobs *scan.Jobs, covers *reader.Covers) {
	registerManagement(mux, lib, accounts)
	registerUpdate(mux)
	registerBookNavigation(mux, lib, tags)
	registerCrossPages(mux, lib)
	registerShelf(mux, lib, tags, covers)
	registerMihonBrowserLinks(mux)
	registerMihonSeries(mux, lib, tags)
	registerMihonReadLists(mux, lib, tags, lists)
	registerOPDS(mux, lib, tags)
	registerOPDSGroups(mux, lib, lists, collections)
	registerOPDSSearch(mux, lib, tags, lists, collections)
	registerGroupSearch(mux, lib, lists, collections, tags)
	registerReadLists(mux, lists, lib)
	registerCollections(mux, collections, lib, tags)
	registerManualSeries(mux, collections, lib, tags)
	checkStamp := sharePageStamps(pageStamp)
	registerCovers(mux, lib, covers, checkStamp)
	registerAdPages(mux, lib, tags)
	registerSimilarity(mux, lib, covers)
	registerImageSearch(mux, lib, accounts)
	registerImageCache(mux, lib, covers)
	registerServerDashboard(mux, lib, tags, jobs, covers, accounts)
	registerSeriesCover(mux, lib, tags, covers)
	mux.HandleFunc("GET /api/readers", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", 403)
			return
		}
		users, err := accounts.Readers()
		if err != nil {
			obs.Fail(w, err, "无法读取账号", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, users)
	})
	readerSetting := func(save func(int64, bool) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
			var value *bool
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64))
			if err != nil || id < 1 || decoder.Decode(&value) != nil || value == nil || decoder.Decode(new(any)) != io.EOF {
				http.Error(w, "无效设置", 400)
				return
			}
			writeReaderChange(w, save(id, *value))
		}
	}
	mux.HandleFunc("PUT /api/readers/{user}/download", readerSetting(accounts.SetDownload))
	mux.HandleFunc("PUT /api/readers/{user}/disabled", readerSetting(accounts.SetDisabled))
	mux.HandleFunc("DELETE /api/readers/{user}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
		if err != nil || id < 1 {
			http.Error(w, "无效读者编号", 400)
			return
		}
		writeReaderChange(w, accounts.DeleteReader(id, reader.RemoveReaderProgress, catalog.RemoveReaderMarks, catalog.RemoveReaderLists))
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
			obs.Fail(w, err, "无法重置密码", 500)
		default:
			w.WriteHeader(204)
		}
	})
	mux.HandleFunc("PATCH /api/readers/{user}/libraries", func(w http.ResponseWriter, r *http.Request) {
		uid, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
		var values map[string]*bool
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil || uid < 1 || decoder.Decode(&values) != nil || values == nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "无效权限", 400)
			return
		}
		changes := make(map[string]bool, len(values))
		for id, allowed := range values {
			if !catalog.ValidLibraryID(id) || allowed == nil {
				http.Error(w, "无效权限", 400)
				return
			}
			changes[id] = *allowed
		}
		writeReaderChange(w, accounts.SetLibraryPermissions(uid, changes))
	})
	mux.HandleFunc("GET /api/library/version", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, struct {
			Version     string `json:"version"`
			WorkVersion uint64 `json:"workVersion"`
		}{lib.Version(), tags.WorkVersion()})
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
		encodeJSON(w, dirs)
	})
	mux.HandleFunc("GET /api/libraries", func(w http.ResponseWriter, r *http.Request) {
		visible, err := readableSources(lib, currentUser(r))
		if err != nil {
			obs.Fail(w, err, "无法读取书库", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, visible)
	})
	offline := func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", http.StatusForbidden)
			return
		}
		id := r.PathValue("id")
		if !catalog.ValidLibraryID(id) {
			http.Error(w, "无效书库", http.StatusBadRequest)
			return
		}
		var err error
		var preview catalog.VolumePreview
		if r.Method == http.MethodPost {
			var expected string
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128)).Decode(&expected) != nil || len(expected) != 64 {
				http.Error(w, "无效的离线卷册确认信息", 400)
				return
			}
			preview.Count, err = lib.ClearOfflineVolumes(r.Context(), id, expected, lists.RemoveOfflineMembers, collections.RemoveManualOffline, progress.RemoveOfflineProgress, covers.RemoveOfflineCovers)
			if err == nil && preview.Count > 0 {
				err = collections.RefreshManualSeries(tags)
			}
		} else {
			preview, err = lib.PreviewOfflineVolumes(r.Context(), id)
		}
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, catalog.ErrOfflineLibrary), errors.Is(err, catalog.ErrOfflineCandidatesChanged):
			http.Error(w, err.Error(), http.StatusConflict)
		case err != nil:
			obs.Fail(w, err, "无法检查离线卷册", http.StatusInternalServerError)
		default:
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("Content-Type", "application/json")
			encodeJSON(w, preview)
		}
	}
	mux.HandleFunc("GET /api/libraries/{id}/offline", offline)
	mux.HandleFunc("POST /api/libraries/{id}/offline", offline)
	mux.HandleFunc("POST /api/libraries/{id}/import", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !catalog.ValidLibraryID(id) {
			http.Error(w, "无效书库", 400)
			return
		}
		query := r.URL.Query()
		body := http.MaxBytesReader(w, r.Body, 2<<30)
		var err error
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
			obs.Fail(w, err, "无法导入卷册", 500)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(201)
			encodeJSON(w, book)
		}
	})
	for _, method := range []string{"GET", "PUT"} {
		mux.HandleFunc(method+" /api/admin/scan-schedule", func(w http.ResponseWriter, r *http.Request) {
			if !currentUser(r).Admin {
				http.Error(w, "需要管理员权限", 403)
				return
			}
			if r.Method != http.MethodPut {
				plan, err := lib.ScanSchedule()
				if err != nil {
					obs.Fail(w, err, "无法读取扫描计划", 500)
					return
				}
				w.Header().Set("Cache-Control", "private, no-store")
				writeJSON(w, r, plan, false)
				return
			}
			var plan scan.Plan
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
			if dec.Decode(&plan) != nil || dec.Decode(new(any)) != io.EOF {
				http.Error(w, scan.ErrPlan.Error(), 400)
				return
			}
			start := time.Now()
			if err := lib.SetScanSchedule(plan); err != nil {
				obs.Fail(w, err, "无法保存扫描计划", 500)
				return
			}
			obs.Event(r.Context(), "library.scan_schedule", start, nil, slog.String("mode", plan.Mode))
			w.WriteHeader(http.StatusNoContent)
		})
	}
	mux.HandleFunc("PATCH /api/libraries/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var input catalog.LibraryPatch
		if !catalog.ValidLibraryID(id) || json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input) != nil || (input.Name == nil && input.AutoCollections == nil && input.ImageSearch == nil) {
			http.Error(w, "无效书库", 400)
			return
		}
		start := time.Now()
		source, err := lib.UpdateLibrary(id, input)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, catalog.ErrLibraryName):
			http.Error(w, err.Error(), 400)
		case errors.Is(err, catalog.ErrDuplicateLibraryName):
			http.Error(w, err.Error(), 409)
		case err != nil:
			obs.Fail(w, err, "无法保存书库配置", 500)
		default:
			if input.ImageSearch != nil {
				obs.Event(r.Context(), "library.image_search", start, nil, slog.String("library_id", id), slog.Bool("enabled", source.ImageSearch))
			}
			if input.AutoCollections != nil {
				obs.Event(r.Context(), "library.auto_collections", start, nil, slog.String("library_id", id), slog.Bool("enabled", source.AutoCollections))
			}
			w.Header().Set("Content-Type", "application/json")
			encodeJSON(w, source)
		}
	})
	mux.HandleFunc("DELETE /api/libraries/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", 403)
			return
		}
		id := r.PathValue("id")
		if !catalog.ValidLibraryID(id) {
			http.NotFound(w, r)
			return
		}
		err := lib.RemoveLibrary(id, tags.RemoveLibraryData, lists.RemoveLibraryMembers,
			collections.RemoveLibraryMembers, collections.RemoveManualLibrary, progress.RemoveLibraryProgress, covers.RemoveLibraryCovers, accounts.RemoveLibraryPermissions)
		if err == nil {
			err = collections.RefreshManualSeries(tags)
		}
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, catalog.ErrPrimaryLibrary):
			http.Error(w, err.Error(), 409)
		case err != nil:
			obs.Fail(w, err, "无法移除书库", 500)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("POST /api/libraries", func(w http.ResponseWriter, r *http.Request) {
		input := struct {
			Name, Path      string
			AutoCollections bool `json:"autoCollections"`
			ImageSearch     bool `json:"imageSearch"`
		}{}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "无效书库", 400)
			return
		}
		if jobs == nil {
			http.Error(w, "扫描任务不可用", 500)
			return
		}
		start := time.Now()
		source, jobID, err := lib.RegisterLibrary(jobs, input.Name, input.Path, input.AutoCollections, input.ImageSearch)
		switch {
		case errors.Is(err, catalog.ErrLibraryName), errors.Is(err, catalog.ErrLibraryPath), errors.Is(err, catalog.ErrLibraryOverlap):
			http.Error(w, err.Error(), 400)
			return
		case err != nil:
			obs.Fail(w, err, "无法登记书库和扫描任务", 500)
			return
		}
		obs.Note(r.Context(), slog.Int64("job_id", jobID), slog.String("library_id", source.ID))
		w.Header().Set("X-Scan-Job-Id", strconv.FormatInt(jobID, 10))
		w.Header().Set("Content-Type", "application/json")
		obs.Event(r.Context(), "library.image_search", start, nil, slog.String("library_id", source.ID), slog.Int64("job_id", jobID), slog.Bool("enabled", source.ImageSearch))
		obs.Event(r.Context(), "library.auto_collections", start, nil, slog.String("library_id", source.ID), slog.Int64("job_id", jobID), slog.Bool("enabled", source.AutoCollections))
		w.WriteHeader(201)
		encodeJSON(w, source)
	})
	mux.HandleFunc("GET /api/books/{id}", func(w http.ResponseWriter, r *http.Request) {
		defer covers.BeginForeground(150 * time.Millisecond)()
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) {
			http.NotFound(w, r)
			return
		}
		obs.Note(r.Context(), slog.String("book_id", book.ID), slog.String("library_id", book.LibraryID))
		started := time.Now()
		detail, err := tags.Detail(book)
		obs.Note(r.Context(), obs.Elapsed("detail_ms", started))
		if err != nil {
			obs.Fail(w, err, "无法读取卷册详情", 500)
			return
		}
		type bookResponse struct {
			catalog.BookDetail
			Webtoon *bool `json:"webtoon,omitempty"`
		}
		result := bookResponse{BookDetail: detail}
		if r.URL.Query().Get("reader") == "1" {
			strip := false
			if detail.Format != "epub" {
				pages, _ := book.BodyPages(0, reader.StripSample)
				strip = reader.InspectStrip(r.Context(), book.Path, book.Pages, pages)
			}
			result.Webtoon = &strip
		}
		if r.URL.Query().Get("overview") == "1" {
			user := currentUser(r)
			page, err := progress.RecordedPage(user.ID, book.ID)
			if err != nil {
				obs.Fail(w, err, "无法读取进度", 500)
				return
			}
			marks, err := lib.BookMarks(r.Context(), user.ID, book.ID)
			if err != nil {
				obs.Fail(w, err, "无法读取个人清单", 500)
				return
			}
			writeJSON(w, r, struct {
				bookResponse
				catalog.BookMarks
				RecordedPage int  `json:"recordedPage"`
				Download     bool `json:"download"`
			}{result, marks, min(page, book.Pages), user.Download}, true)
			return
		}
		writeJSON(w, r, result, true)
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
			http.Error(w, "无法保存元数据，请检查字段和日期", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, book)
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
			obs.Fail(w, err, "无法保存标签", 500)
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
			obs.Fail(w, err, "cannot save tags", 500)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/library/scan", func(w http.ResponseWriter, r *http.Request) {
		var scope scan.Scope
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(query["library"]) > 1 || len(query["kind"]) > 1 {
			http.Error(w, "无效的扫描参数", 400)
			return
		}
		if query.Has("library") {
			id := query.Get("library")
			if !catalog.ValidLibraryID(id) {
				http.Error(w, "书库标识无效", http.StatusBadRequest)
				return
			}
			sources, err := lib.Sources()
			if err != nil {
				obs.Fail(w, err, "无法读取书库", http.StatusInternalServerError)
				return
			}
			for _, source := range sources {
				if source.ID == id {
					scope = scan.Scope{LibraryID: id, LibraryName: source.Name}
					break
				}
			}
			if scope.LibraryID == "" {
				http.Error(w, "书库不存在", http.StatusNotFound)
				return
			}
		}
		scope.Kind = scan.Kind(query.Get("kind"))
		if query.Has("directory") {
			scope.Directory = query.Get("directory")
			if scope.LibraryID == "" || scope.Kind != scan.Scan || len(query["directory"]) != 1 || !validLibraryPath(scope.Directory) {
				http.Error(w, "目录扫描须指定一个书库和一个有效的相对子目录，仅支持普通扫描", 400)
				return
			}
		}
		switch scope.Kind {
		case scan.Scan, scan.Full, scan.DeepScan, scan.Metadata, scan.Analysis:
		default:
			http.Error(w, "无效的书库维护操作", 400)
			return
		}
		if scope.Kind != scan.Scan && scope.Kind != scan.Full && scope.LibraryID == "" {
			http.Error(w, "请选择书库", 400)
			return
		}
		id, err := jobs.Start(scope, query.Get("retryFailed") == "true")
		if errors.Is(err, scan.ErrBusy) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err != nil {
			obs.Fail(w, err, "cannot read library", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		obs.Note(r.Context(), slog.Int64("job_id", id), slog.String("library_id", scope.LibraryID))
		w.WriteHeader(http.StatusAccepted)
		encodeJSON(w, map[string]int64{"id": id})
	})
	taskLibraries := func() (map[string]bool, error) {
		sources, err := lib.Sources()
		if err != nil {
			return nil, err
		}
		active := make(map[string]bool, len(sources))
		for _, source := range sources {
			active[source.ID] = true
		}
		return active, nil
	}
	mux.HandleFunc("POST /api/tasks/cancel", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", 403)
			return
		}
		id, ok := optionalPositive(r.URL.Query(), "jobId")
		if !ok || id == 0 {
			http.Error(w, "任务编号无效", 400)
			return
		}
		obs.Note(r.Context(), slog.Int64("job_id", id))
		if err := jobs.Cancel(id); errors.Is(err, scan.ErrNotRunning) {
			http.Error(w, err.Error(), 409)
		} else if err != nil {
			obs.Fail(w, err, "无法停止任务", 500)
		} else {
			w.WriteHeader(http.StatusAccepted)
		}
	})
	mux.HandleFunc("GET /api/tasks/status", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", 403)
			return
		}
		id, ok := optionalPositive(r.URL.Query(), "jobId")
		if !ok {
			http.Error(w, "任务编号无效", 400)
			return
		}
		start := time.Now()
		status, err := jobs.Status(r.Context(), id)
		obs.Note(r.Context(), obs.Elapsed("query_ms", start))
		if err != nil {
			obs.Fail(w, err, "无法读取任务状态", 500)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		if status == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		obs.Note(r.Context(), slog.Int64("job_id", status.ID))
		result := struct {
			*scan.Status
			ActiveLibraries map[string]bool `json:"activeLibraries,omitempty"`
		}{Status: status}
		if id == 0 {
			result.ActiveLibraries, err = taskLibraries()
			if err != nil {
				obs.Fail(w, err, "无法读取书库", 500)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, result)
	})
	mux.HandleFunc("GET /api/tasks", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", 403)
			return
		}
		q := r.URL.Query()
		page, valid := catalogPage(q)
		before, validBefore := optionalPositive(q, "before")
		if !valid || !validBefore || (before > 0 && q.Has("page")) {
			http.Error(w, "任务页码或起始编号无效", http.StatusBadRequest)
			return
		}
		start := time.Now()
		history, total, err := jobs.History(r.Context(), scan.HistoryWindow{Page: page, Before: before})
		obs.Note(r.Context(), obs.Elapsed("history_ms", start))
		if err != nil {
			obs.Fail(w, err, "无法读取任务记录", 500)
			return
		}
		active, err := taskLibraries()
		if err != nil {
			obs.Fail(w, err, "无法读取书库", 500)
			return
		}
		type taskStatus struct {
			scan.Job
			LibraryRemoved bool `json:"libraryRemoved,omitempty"`
		}
		tasks := make([]taskStatus, 0, len(history))
		for _, task := range history {
			tasks = append(tasks, taskStatus{Job: task, LibraryRemoved: task.LibraryID != "" && !active[task.LibraryID]})
		}
		w.Header().Set("X-Total-Count", strconv.Itoa(total))
		writeJSON(w, r, tasks, len(tasks) > 0)
	})
	mux.HandleFunc("GET /api/books/{id}/contents", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) || !strings.EqualFold(filepath.Ext(book.Path), ".epub") {
			http.NotFound(w, r)
			return
		}
		contents, err := archive.EPUBContents(book.Path)
		if err != nil {
			obs.Fail(w, err, "无法读取章节目录", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, contents)
	})
	mux.HandleFunc("GET /api/books/{id}/page-sizes", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) || strings.EqualFold(filepath.Ext(book.Path), ".epub") {
			http.NotFound(w, r)
			return
		}
		query, err := url.ParseQuery(r.URL.RawQuery)
		selected, ok := requestedSizePages(query["pages"], book.Pages)
		if err != nil || !ok {
			http.Error(w, "请按升序指定 1 至 64 个不重复的原页码", http.StatusBadRequest)
			return
		}
		start := time.Now()
		var pages []archive.PageSize
		defer covers.BeginForeground(300 * time.Millisecond)()
		release := covers.BeginForegroundRead()
		items := book.Pages
		if selected == nil {
			pages, err = archive.PageSizes(r.Context(), book.Path, book.Pages)
		} else {
			items = len(selected)
			pages, err = archive.SamplePageSizes(r.Context(), book.Path, book.Pages, selected, false)
		}
		release()
		obs.Note(r.Context(), obs.Elapsed("sizes_ms", start), slog.Int("items", items), slog.Int("pages", book.Pages))
		if r.Context().Err() != nil {
			return
		}
		if err != nil {
			obs.Fail(w, err, "无法读取页面尺寸", http.StatusInternalServerError)
			return
		}
		writePageSizes(w, r, pages)
	})
	servePage := func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		index := r.PathValue("page")
		query := r.URL.Query()
		streamType := ""
		if zeroBased := r.PathValue("pageNumber"); zeroBased != "" {
			// OPDS-PSE uses zero-based indexes and a fixed representation.
			streamType = pseMediaType(book)
			if streamType == "" {
				http.NotFound(w, r)
				return
			}
			index, query = zeroBased, nil
		}
		n, err := strconv.Atoi(index)
		if streamType != "" {
			n++
		}
		if !ok || !currentUser(r).CanRead(book.LibraryID) || err != nil || n < 1 || n > book.Pages {
			http.NotFound(w, r)
			return
		}
		warm := query.Get("warm") == "1"
		strip := query.Get("thumbnail") == "strip"
		thumbnail := warm || strip || query.Get("thumbnail") == "1"
		convertPNG := streamType == "image/png" || (!thumbnail && query.Get("convert") == "png")
		obs.Note(r.Context(), slog.String("book_id", book.ID), slog.String("library_id", book.LibraryID), slog.Int("page", n))
		if !warm {
			defer covers.BeginForeground(300 * time.Millisecond)()
		}
		ext := strings.ToLower(filepath.Ext(book.Path))
		if thumbnail {
			if err := covers.AcquirePreview(r.Context()); err != nil {
				return
			}
			defer covers.ReleasePreview()
		}
		if thumbnail && ext == ".epub" {
			http.NotFound(w, r)
			return
		}
		variant, mode := "", "original"
		switch {
		case thumbnail:
			variant, mode = reader.ThumbnailVariant, "thumbnail"
			if strip {
				variant = reader.StripVariant
				obs.Note(r.Context(), slog.Bool("strip", true))
			}
			if warm {
				mode = "warm"
			}
		case convertPNG:
			variant, mode = "-png-v2", "png"
		}
		obs.Note(r.Context(), slog.String("variant", mode))
		var stamp string
		// A RAR page may depend on other volumes whose versions are unknown.
		if thumbnail || (ext != ".rar" && ext != ".cbr") {
			stamp = checkStamp(r.Context(), book.Path)
			if r.Context().Err() != nil {
				return
			}
		}
		if warm {
			w.Header().Set("Cache-Control", "private, no-store")
			if stamp != "" {
				for _, page := range []int{n, n + 1, n - 1, n + 2} {
					if page < 1 || page > book.Pages || book.IsAd(page) {
						continue
					}
					if _, _, err := pageThumbnail(r.Context(), covers, book, page, stamp, variant, true); err != nil {
						obs.Note(r.Context(), slog.Bool("warm_incomplete", true))
						break
					}
				}
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !thumbnail {
			defer covers.BeginForegroundRead()()
		}
		var reading *reader.ReadingPage
		if !thumbnail && !convertPNG && (ext == ".cbz" || ext == ".zip") && !strings.HasPrefix(r.URL.Path, "/api/v1/") {
			quality := query.Get("quality")
			if quality == "large" || quality == "save" {
				reading = &reader.ReadingPage{Path: book.Path, Number: n}
				defer reading.Close()
			}
			if quality == "large" {
				// Resolve to the same cache key as the selected representation.
				// Small pages keep the open archive for streaming.
				source, lookupErr := reading.Source(r.Context())
				if lookupErr != nil {
					if errors.Is(lookupErr, archive.ErrPageMissing) {
						http.NotFound(w, r)
					} else {
						obs.Fail(w, lookupErr, "cannot open page", 500)
					}
					return
				}
				if reader.LargeReadingImage(source) {
					quality = "save"
				}
				obs.Note(r.Context(), slog.Bool("large_only", true))
			}
			if quality == "save" {
				variant = readingVariant
				obs.Note(r.Context(), slog.String("variant", "save"))
			}
		}
		validator := reader.PageValidator(book.ID, book.Path, n, stamp, variant)
		if validator != "" && r.Header.Get("If-None-Match") == validator {
			w.Header().Set("ETag", validator)
			w.Header().Set("Cache-Control", "private, no-cache")
			obs.Note(r.Context(), slog.String("cache", "validated"))
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if variant == readingVariant {
			data, err := covers.ReadingImage(reader.WithCacheBook(r.Context(), book.ID), reading, validator)
			if r.Context().Err() != nil {
				return
			}
			obs.Note(r.Context(), slog.Bool("original_fallback", err != nil || data == nil))
			if err == nil && data != nil {
				serveImage(w, r, data, validator)
				return
			}
			if err != nil {
				obs.Event(r.Context(), "page.fallback", time.Now(), err, slog.Int("page", n), slog.String("book_id", book.ID))
				// A transient decode failure should not pin the fallback in a client cache.
				validator = ""
				w.Header().Set("Cache-Control", "private, no-store")
			}
		}
		if thumbnail {
			data, provisional, err := pageThumbnail(r.Context(), covers, book, n, stamp, variant, false)
			if err != nil {
				obs.Fail(w, err, "cannot render page thumbnail", http.StatusInternalServerError)
				return
			}
			if provisional {
				validator = ""
				obs.Note(r.Context(), slog.Bool("preview_pending", true))
			}
			serveImage(w, r, data, validator)
			return
		}
		var stream io.ReadCloser
		var kind string
		if convertPNG {
			stream, err = covers.PNGPage(r.Context(), book.Path, n, validator)
			kind = "image/png"
			if errors.Is(err, reader.ErrPageConversion) {
				http.Error(w, "cannot convert page image", http.StatusUnprocessableEntity)
				return
			}
		} else if reading != nil {
			var file *archive.PageSource
			file, err = reading.Source(r.Context())
			if err == nil {
				stream, err = file.Open()
				kind = file.Kind
			}
		} else {
			stream, kind, err = archive.OpenPage(r.Context(), book.Path, n)
		}
		if errors.Is(err, archive.ErrPageMissing) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			obs.Fail(w, err, "cannot open page", 500)
			return
		}
		defer stream.Close()
		if validator != "" {
			w.Header().Set("ETag", validator)
			w.Header().Set("Cache-Control", "private, no-cache")
		}
		w.Header().Set("Content-Type", kind)
		if _, err := io.Copy(w, stream); err != nil {
			obs.Failed(w, err, "page.stream")
			panic(http.ErrAbortHandler)
		}
	}
	mux.HandleFunc("GET /api/books/{id}/pages/{page}", servePage)
	mux.HandleFunc("GET "+atomPrefix+"books/{id}/pages/{pageNumber}", servePage)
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
}

func pageThumbnail(ctx context.Context, covers *reader.Covers, book catalog.Book, page int, stamp, variant string, warm bool) ([]byte, bool, error) {
	ctx = reader.WithPreviewBook(ctx, book.ID, stamp)
	key := reader.PageValidator(book.ID, book.Path, page, stamp, variant)
	// Match the current file, even if it changed since the last catalog scan.
	if page == 1 && stamp != "" && variant == reader.ThumbnailVariant {
		data, err := covers.FirstPreview(ctx, book.ID, book.Path, book.CoverVersion(catalog.StampedVersion(archive.AnalysisVersion(book.Path), stamp)))
		if err != nil || data != nil {
			return data, false, err
		}
	}
	if stamp != "" {
		ctx = archive.WithReadingVersion(ctx, book.Path, stamp)
	}
	if variant == reader.StripVariant {
		return covers.StripPreview(ctx, book.Path, page, key, warm)
	}
	if warm {
		return nil, false, covers.WarmPreview(ctx, book.Path, page, key)
	}
	return covers.Preview(ctx, book.Path, page, key)
}

func pageStamp(path string) string {
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		return archive.FileVersion(info)
	}
	return ""
}

func serveImage(w http.ResponseWriter, r *http.Request, data []byte, validator string) {
	if validator != "" {
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Set("ETag", validator)
	} else {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	contentType := http.DetectContentType(data)
	obs.Note(r.Context(), slog.String("output_type", contentType))
	w.Header().Set("Content-Type", contentType)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

const readingVariant = "-reading-v5"

func writeReaderChange(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		http.Error(w, "读者不存在", 404)
	case err != nil:
		obs.Fail(w, err, "无法更新读者", 500)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
