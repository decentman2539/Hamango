package httpapi

import (
	"cmp"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"hamango/internal/catalog"
	obs "hamango/internal/observability"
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

func mihonReadListDate(timestamp int64) string {
	if timestamp == 0 {
		return ""
	}
	return time.Unix(0, timestamp).UTC().Format(time.RFC3339Nano)
}

func registerMihonReadLists(mux routes, lib *catalog.Library, tags *catalog.Tags, lists *catalog.ReadLists) {
	if lists == nil {
		return
	}
	visible := func(row catalog.ReadList, scope []string) mihonReadList {
		result := mihonReadList{ID: strconv.FormatInt(row.ID, 10), Name: row.Name, BookIDs: make([]string, 0, len(row.Books))}
		for _, id := range row.Books {
			if book, ok := lib.Lookup(id); ok && slices.Contains(scope, book.LibraryID) && !strings.EqualFold(filepath.Ext(book.Path), ".epub") {
				result.BookIDs = append(result.BookIDs, id)
			}
		}
		result.CreatedDate = mihonReadListDate(row.CreatedAt)
		result.LastModifiedDate = mihonReadListDate(row.ModifiedAt)
		result.Filtered = len(result.BookIDs) != len(row.Books)
		return result
	}
	mux.HandleFunc("GET "+mihonReadListsPath, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		page, size := 0, mihonPageSize
		unpaged := query.Get("unpaged") == "true"
		if !unpaged {
			var err error
			if raw := query.Get("page"); raw != "" {
				page, err = strconv.Atoi(raw)
				if err != nil || page < 0 || page >= maxCatalogPage {
					http.Error(w, "无效页码", 400)
					return
				}
			}
			if raw := query.Get("size"); raw != "" {
				size, err = strconv.Atoi(raw)
				if err != nil || size < 1 || size > 2000 {
					http.Error(w, "无效分页大小", 400)
					return
				}
			}
		}
		scope, err := visibleLibraries(lib, r, "")
		if err != nil {
			obs.Fail(w, err, "无法读取书库", 500)
			return
		}
		if values := query["library_id"]; len(values) > 0 {
			requested := strings.Split(strings.Join(values, ","), ",")
			scope = slices.DeleteFunc(scope, func(id string) bool { return !slices.Contains(requested, id) })
		}
		rows, err := lists.ForUser(currentUser(r).ID).All()
		if err != nil {
			obs.Fail(w, err, "无法读取书单", 500)
			return
		}
		term := strings.ToLower(mihonSearchEscapes.Replace(strings.TrimSpace(query.Get("search"))))
		sortField, direction, _ := strings.Cut(query.Get("sort"), ",")
		switch sortField {
		case "name":
			if direction == "desc" {
				slices.Reverse(rows)
			}
		case "createdDate", "lastModifiedDate":
			slices.SortFunc(rows, func(a, b catalog.ReadList) int {
				left, right := a.CreatedAt, b.CreatedAt
				if sortField == "lastModifiedDate" {
					left, right = a.ModifiedAt, b.ModifiedAt
				}
				switch {
				case left == right:
					return cmp.Compare(a.ID, b.ID)
				case left == 0:
					return 1
				case right == 0:
					return -1
				case direction == "desc":
					return cmp.Compare(right, left)
				default:
					return cmp.Compare(left, right)
				}
			})
		}
		content := make([]mihonReadList, 0, mihonPageSize)
		offset, total := page*size, 0
		for _, row := range rows {
			if !strings.Contains(strings.ToLower(row.Name), term) {
				continue
			}
			dto := visible(row, scope)
			if len(dto.BookIDs) == 0 {
				continue
			}
			if unpaged || (total >= offset && len(content) < size) {
				content = append(content, dto)
			}
			total++
		}
		w.Header().Set("Content-Type", "application/json")
		if unpaged {
			size = total
		}
		encodeJSON(w, mihonPagination(content, total, offset, size))
	})
	for _, suffix := range []string{"", "/books", "/thumbnail"} {
		mux.HandleFunc("GET "+mihonReadListsPath+"/{id}"+suffix, func(w http.ResponseWriter, r *http.Request) {
			id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
			if err != nil || id <= 0 {
				http.NotFound(w, r)
				return
			}
			row, found, err := lists.ForUser(currentUser(r).ID).Find(id)
			if err != nil {
				obs.Fail(w, err, "无法读取书单", 500)
				return
			}
			if !found {
				http.NotFound(w, r)
				return
			}
			scope, err := visibleLibraries(lib, r, "")
			if err != nil {
				obs.Fail(w, err, "无法读取书库", 500)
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
					obs.Fail(w, err, "无法读取分卷顺序", 500)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				encodeJSON(w, mihonPagination(books, len(books), 0, len(books)))
			default:
				w.Header().Set("Content-Type", "application/json")
				encodeJSON(w, dto)
			}
		})
	}
}
