package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
)

func Handler(lib *catalog.Library, tags *catalog.Tags, accounts *access.Accounts, progress *reader.Progress, lists *catalog.ReadLists, collections *catalog.Collections, jobs *scan.Jobs, covers *reader.Covers) http.Handler {
	mux := http.NewServeMux()
	registerShelf(mux, lib, tags)
	registerOPDS(mux, lib, tags)
	registerOPDSGroups(mux, lib, lists, collections)
	registerOPDSSearch(mux, lib, tags, lists, collections)
	registerGroupSearch(mux, lib, lists, collections)
	registerReadLists(mux, lists, lib)
	registerCollections(mux, collections, lib)
	registerCovers(mux, lib, covers)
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
		id, err := jobs.Start(r.URL.Query().Get("retryFailed") == "true")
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
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(history)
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
	mux.HandleFunc("GET /api/books/{id}/pages/{page}", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		n, err := strconv.Atoi(r.PathValue("page"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) || err != nil || n < 1 || n > book.Pages {
			http.NotFound(w, r)
			return
		}
		var validator string
		if ext := strings.ToLower(filepath.Ext(book.Path)); ext == ".cbz" || ext == ".zip" {
			if info, err := os.Stat(book.Path); err == nil && info.Mode().IsRegular() {
				if version := scan.FileVersion(info); version != "" {
					validator = fmt.Sprintf(`W/"%s-%d-%d-%s"`, book.ID, archive.AnalysisVersion(book.Path), n, version)
				}
				if validator != "" && r.Header.Get("If-None-Match") == validator {
					w.Header().Set("ETag", validator)
					w.Header().Set("Cache-Control", "private, no-cache")
					w.WriteHeader(http.StatusNotModified)
					return
				}
			}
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
		if validator != "" {
			w.Header().Set("ETag", validator)
			w.Header().Set("Cache-Control", "private, no-cache")
		}
		w.Header().Set("Content-Type", kind)
		io.Copy(w, stream)
	})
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
	mux.Handle("GET /", http.FileServer(http.Dir("web/dist")))
	return withAccounts(mux, accounts, progress, lib)
}
