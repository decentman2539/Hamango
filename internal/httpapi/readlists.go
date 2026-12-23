package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"

	"hamango/internal/catalog"
	obs "hamango/internal/observability"
)

const maxMemberPage = 10_000_000

const (
	saveListRoute      = "POST /api/readlists"
	previewListRoute   = "POST /api/readlists/cbl-preview"
	editListRoute      = "PATCH /api/readlists/{id}"
	deleteListRoute    = "DELETE /api/readlists/{id}"
	changeMembersRoute = "PATCH /api/readlists/{id}/members"
)

// Use the registered route, not a URL prefix, for the reader write exceptions.
func personalListWrite(app http.Handler, r *http.Request) bool {
	mux, ok := app.(*obs.Mux)
	if !ok {
		return false
	}
	_, pattern := mux.Handler(r)
	switch pattern {
	case saveListRoute, previewListRoute, editListRoute, deleteListRoute, changeMembersRoute:
		return true
	}
	return false
}

func registerReadLists(mux routes, all *catalog.ReadLists, lib *catalog.Library) {
	owner := func(w http.ResponseWriter, store *catalog.ReadLists, id int64) (bool, bool) {
		public, err := store.OwnedVisibility(id)
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "书单不存在", 404)
			return false, false
		}
		if err != nil {
			obs.Fail(w, err, "无法读取书单", 500)
			return false, false
		}
		return public, true
	}

	edit := func(w http.ResponseWriter, r *http.Request) {
		store := all.ForUser(currentUser(r).ID)
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id < 1 {
			http.NotFound(w, r)
			return
		}
		revision, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
		if err != nil || revision < 1 {
			http.Error(w, "无效书单版本", 400)
			return
		}
		if _, ok := owner(w, store, id); !ok {
			return
		}
		if r.Method == http.MethodDelete {
			err = store.Delete(id, revision)
		} else {
			var input struct {
				Name   *string
				Public *bool
			}
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input) != nil {
				http.Error(w, "无效书单名称", 400)
				return
			}
			err = store.Settings(id, revision, input.Name, input.Public)
		}
		switch {
		case errors.Is(err, catalog.ErrStaleList):
			http.Error(w, err.Error(), 409)
		case errors.Is(err, catalog.ErrInvalidList):
			http.Error(w, "请填写书单名称", 400)
		case err != nil:
			obs.Fail(w, err, "无法修改书单", 500)
		default:
			w.WriteHeader(204)
		}
	}
	mux.HandleFunc(editListRoute, edit)
	mux.HandleFunc(deleteListRoute, edit)
	mux.HandleFunc("GET /api/readlists/summaries", func(w http.ResponseWriter, r *http.Request) {
		store := all.ForUser(currentUser(r).ID)
		query := r.URL.Query()
		library, series := query.Get("library"), query.Get("series")
		libraries, err := visibleLibraries(lib, r, library)
		if err != nil {
			obs.Fail(w, err, "无法读取书库", 500)
			return
		}
		var id int64
		if r.URL.Query().Has("id") {
			id, err = strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
			if err != nil || id < 1 {
				http.Error(w, "无效书单编号", 400)
				return
			}
		}
		var lists []catalog.ListSummary
		if library != "" || series != "" {
			lists, err = store.ScopedSummaries(id, libraries, series)
		} else {
			lists, err = store.Summaries(id, currentUser(r).Admin, libraries)
		}
		if err != nil {
			obs.Fail(w, err, "无法读取书单", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, lists)
	})
	mux.HandleFunc("GET /api/readlists/{id}/members", func(w http.ResponseWriter, r *http.Request) {
		store := all.ForUser(currentUser(r).ID)
		id, e1 := strconv.ParseInt(r.PathValue("id"), 10, 64)
		page, valid := parsePage(r.URL.Query().Get("page"), maxMemberPage)
		if e1 != nil || !valid {
			http.Error(w, "无效页码或书单", 400)
			return
		}
		libraries, err := visibleLibraries(lib, r, "")
		if err != nil {
			obs.Fail(w, err, "无法读取书库", 500)
			return
		}
		ids, err := store.MemberIDs(id, (page-1)*24, currentUser(r).Admin, libraries)
		if err != nil {
			obs.Fail(w, err, "无法读取书单", 500)
			return
		}
		reading, err := store.Reading(id, currentUser(r).ID, libraries)
		if err != nil {
			obs.Fail(w, err, "无法读取书单进度", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, map[string]any{"reading": reading, "ids": ids, "cards": lib.BookCards(ids, currentUser(r).CanRead)})
	})
	mux.HandleFunc(changeMembersRoute, func(w http.ResponseWriter, r *http.Request) {
		store := all.ForUser(currentUser(r).ID)
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var change struct {
			Book, Action string
			Books        []string
			Revision     int64
		}
		if err != nil || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&change) != nil {
			http.Error(w, "无效书单操作", 400)
			return
		}
		if _, ok := owner(w, store, id); !ok {
			return
		}
		canRead := func(id string) bool {
			b, ok := lib.Lookup(id)
			return ok && currentUser(r).CanRead(b.LibraryID)
		}
		var added int
		if change.Action == "append" {
			if len(change.Books) == 0 {
				http.Error(w, "请选择卷册", 400)
				return
			}
			for _, book := range change.Books {
				if !canRead(book) {
					http.Error(w, "书籍已移出书库", 400)
					return
				}
			}
			added, err = store.AppendBooks(id, change.Revision, change.Books)
		} else {
			if (change.Action == "add" || !currentUser(r).Admin) && !canRead(change.Book) {
				http.Error(w, "书籍已移出书库", 400)
				return
			}
			if currentUser(r).Admin {
				canRead = nil // Administrators can also manage offline entries in their own lists.
			}
			err = store.ChangeMember(id, change.Revision, change.Book, change.Action, canRead)
		}
		switch {
		case errors.Is(err, catalog.ErrStaleList):
			http.Error(w, err.Error(), 409)
		case errors.Is(err, catalog.ErrInvalidList):
			http.Error(w, "无效的成员变更", 400)
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case err != nil:
			obs.Fail(w, err, "无法保存书单", 500)
		case change.Action == "append":
			w.Header().Set("Content-Type", "application/json")
			encodeJSON(w, map[string]int{"added": added})
		default:
			w.WriteHeader(204)
		}
	})
	mux.HandleFunc("GET /api/readlists/{id}/navigation/{book}", func(w http.ResponseWriter, r *http.Request) {
		store := all.ForUser(currentUser(r).ID)
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id < 1 {
			http.NotFound(w, r)
			return
		}
		libraries, err := visibleLibraries(lib, r, "")
		if err != nil {
			obs.Fail(w, err, "无法读取书库", 500)
			return
		}
		navigation, err := store.Navigation(id, r.PathValue("book"), libraries)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			obs.Fail(w, err, "无法读取书单", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, navigation)
	})
	mux.HandleFunc("GET /api/readlists", func(w http.ResponseWriter, r *http.Request) {
		store := all.ForUser(currentUser(r).ID)
		lists, err := store.All()
		if err != nil {
			obs.Fail(w, err, "无法读取书单", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		available := r.URL.Query().Get("available") == "true"
		visible := lists[:0]
		for _, list := range lists {
			if !list.Owned || !currentUser(r).Admin || available {
				items := list.Books[:0]
				for _, id := range list.Books {
					if b, ok := lib.Lookup(id); ok && currentUser(r).CanRead(b.LibraryID) {
						items = append(items, id)
					}
				}
				list.Books = items
			}
			if len(list.Books) > 0 || (list.Owned && !available) {
				visible = append(visible, list)
			}
		}
		encodeJSON(w, visible)
	})
	mux.HandleFunc("GET /api/readlists/{id}/cbl", func(w http.ResponseWriter, r *http.Request) {
		store := all.ForUser(currentUser(r).ID)
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id < 1 {
			http.NotFound(w, r)
			return
		}
		libraries, err := visibleLibraries(lib, r, "")
		if err != nil {
			obs.Fail(w, err, "无法读取书库", 500)
			return
		}
		data, err := store.ExportCBL(lib, id, libraries)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			obs.Fail(w, err, "无法导出书单", 500)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "readlist-" + strconv.FormatInt(id, 10) + ".cbl"}))
		w.Header().Set("Cache-Control", "private, no-store")
		w.Write(data)
	})
	mux.HandleFunc(previewListRoute, func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, "无法读取书单文件，文件上限为 1 MiB", 400)
			return
		}
		libraries, err := visibleLibraries(lib, r, "")
		if err != nil {
			obs.Fail(w, err, "无法读取书库", 500)
			return
		}
		preview, err := lib.PreviewCBL(bytes.NewReader(data), libraries)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, preview)
	})
	mux.HandleFunc(saveListRoute, func(w http.ResponseWriter, r *http.Request) {
		store := all.ForUser(currentUser(r).ID)
		var list catalog.ReadList
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&list) != nil {
			http.Error(w, "无效书单", 400)
			return
		}
		if list.ID != 0 {
			public, ok := owner(w, store, list.ID)
			if !ok {
				return
			}
			list.Public = public
		}
		list.Owned = true
		for _, id := range list.Books {
			if book, ok := lib.Lookup(id); !ok || !currentUser(r).CanRead(book.LibraryID) {
				http.Error(w, "书籍已移出书库", 400)
				return
			}
		}
		err := store.Save(&list)
		switch {
		case errors.Is(err, catalog.ErrInvalidList):
			http.Error(w, err.Error(), 400)
		case errors.Is(err, catalog.ErrStaleList):
			http.Error(w, err.Error(), 409)
		case err != nil:
			obs.Fail(w, err, "无法保存书单", 500)
		default:
			w.Header().Set("Content-Type", "application/json")
			encodeJSON(w, list)
		}
	})
}
