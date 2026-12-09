package httpapi

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"mangagopher/internal/catalog"
)

const mihonReadListsPath = "/api/v1/readlists"

type mihonReadList struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Summary          string   `json:"summary"`
	BookIDs          []string `json:"bookIds"`
	CreatedDate      string   `json:"createdDate"`
	LastModifiedDate string   `json:"lastModifiedDate"`
	Filtered         bool     `json:"filtered"`
}

func registerMihonReadLists(mux *http.ServeMux, lib *catalog.Library, tags *catalog.Tags, lists *catalog.ReadLists) {
	if lists == nil {
		return
	}
	visible := func(row catalog.ReadList, scope []int64) mihonReadList {
		result := mihonReadList{ID: strconv.FormatInt(row.ID, 10), Name: row.Name, BookIDs: make([]string, 0, len(row.Books))}
		for _, id := range row.Books {
			if book, ok := lib.Lookup(id); ok && slices.Contains(scope, book.LibraryID) && !strings.EqualFold(filepath.Ext(book.Path), ".epub") {
				result.BookIDs = append(result.BookIDs, id)
			}
		}
		result.Filtered = len(result.BookIDs) != len(row.Books)
		return result
	}
	mux.HandleFunc("GET "+mihonReadListsPath, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		page := 0
		if raw := query.Get("page"); raw != "" {
			var err error
			page, err = strconv.Atoi(raw)
			if err != nil || page < 0 || page >= maxCatalogPage {
				http.Error(w, "无效页码", 400)
				return
			}
		}
		scope, err := visibleLibraries(lib, r, "")
		if err != nil {
			http.Error(w, "无法读取书库", 500)
			return
		}
		if raw := query.Get("library_id"); raw != "" {
			requested := strings.Split(raw, ",")
			scope = slices.DeleteFunc(scope, func(id int64) bool { return !slices.Contains(requested, strconv.FormatInt(id, 10)) })
		}
		rows, err := lists.All()
		if err != nil {
			http.Error(w, "无法读取书单", 500)
			return
		}
		term := strings.ToLower(strings.TrimSpace(query.Get("search")))
		if query.Get("sort") == "name,desc" {
			slices.Reverse(rows)
		}
		content := make([]mihonReadList, 0, mihonPageSize)
		offset, total := page*mihonPageSize, 0
		for _, row := range rows {
			if !strings.Contains(strings.ToLower(row.Name), term) {
				continue
			}
			dto := visible(row, scope)
			if len(dto.BookIDs) == 0 {
				continue
			}
			if total >= offset && len(content) < mihonPageSize {
				content = append(content, dto)
			}
			total++
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(mihonPagination(content, total, offset, mihonPageSize))
	})
	for _, suffix := range []string{"", "/books", "/thumbnail"} {
		mux.HandleFunc("GET "+mihonReadListsPath+"/{id}"+suffix, func(w http.ResponseWriter, r *http.Request) {
			id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
			if err != nil || id <= 0 {
				http.NotFound(w, r)
				return
			}
			row, found, err := lists.Find(id)
			if err != nil {
				http.Error(w, "无法读取书单", 500)
				return
			}
			if !found {
				http.NotFound(w, r)
				return
			}
			scope, err := visibleLibraries(lib, r, "")
			if err != nil {
				http.Error(w, "无法读取书库", 500)
				return
			}
			dto := visible(row, scope)
			if len(dto.BookIDs) == 0 {
				http.NotFound(w, r)
				return
			}
			switch suffix {
			case "/thumbnail":
				http.Redirect(w, r, "/api/v1/books/"+dto.BookIDs[0]+"/thumbnail", http.StatusTemporaryRedirect)
			case "/books":
				books, err := mihonBooksByID(r, lib, tags, dto.BookIDs)
				if err != nil {
					http.Error(w, "无法读取分卷顺序", 500)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(mihonPagination(books, len(books), 0, len(books)))
			default:
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(dto)
			}
		})
	}
}
