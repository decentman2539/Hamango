package httpapi

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"mangagopher/internal/catalog"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

func registerShelf(mux *http.ServeMux, lib *catalog.Library, store *catalog.Tags) {
	registerSeriesMetadata(mux, store)
	epoch := time.Now().UnixNano()
	handler := func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		allowed, err := visibleLibraries(lib, r, query.Get("library"))
		if err != nil {
			http.Error(w, "无法读取书库", 500)
			return
		}
		if r.URL.Path == "/api/series" || r.URL.Path == "/api/shelf/revision" || (r.URL.Path == "/api/shelf" && !query.Has("excludeList")) {
			user := currentUser(r).ID
			revision, e := store.ShelfRevision(user, len(query["state"]) > 0)
			if e != nil {
				http.Error(w, "无法读取书架版本", 500)
				return
			}
			// Include the authenticated scope even if the catalogue itself is unchanged.
			stamp := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%v/%d", epoch, user, allowed, revision)))
			w.Header().Set("X-Shelf-Revision", fmt.Sprintf("%x", stamp))
			w.Header().Set("Cache-Control", "private, no-store")
			if r.URL.Path == "/api/shelf/revision" {
				w.WriteHeader(204)
				return
			}
		}
		var response any
		switch r.URL.Path {
		case "/api/dashboard":
			var dashboard struct {
				Books    []catalog.ShelfItem   `json:"books"`
				Series   []catalog.ShelfItem   `json:"series"`
				Recent   []catalog.ReadingCard `json:"recent"`
				Continue []catalog.ReadingCard `json:"continue"`
			}
			user := currentUser(r).ID
			dashboard.Books, err = store.RecentCards(allowed, false)
			if err == nil {
				dashboard.Series, err = store.RecentCards(allowed, true)
			}
			if err == nil {
				dashboard.Recent, err = store.ReadingCards(user, allowed, false, 12, 0)
			}
			if err == nil {
				dashboard.Continue, err = store.ReadingCards(user, allowed, true, 12, 0)
			}
			response = dashboard
		case "/api/history":
			page, valid := optionalPage(query, maxHistoryPage)
			if !valid {
				http.Error(w, "无效页码", 400)
				return
			}
			var cards []catalog.ReadingCard
			cards, err = store.ReadingCards(currentUser(r).ID, allowed, false, 25, (page-1)*24)
			response = map[string]any{"items": cards[:min(len(cards), 24)], "hasNext": len(cards) > 24}
		case "/api/shelf/tags":
			response, err = store.ShelfTags(allowed, query.Get("q"), query.Get("after"), 24)
		default:
			page, valid := catalogPage(query)
			const maxTagFilters = 64
			if len(query["tag"])+len(query["excludeTag"]) > maxTagFilters {
				http.Error(w, fmt.Sprintf("包含和排除合计最多可选 %d 个标签", maxTagFilters), http.StatusBadRequest)
				return
			}
			if !valid || len(query["state"]) > 3 {
				http.Error(w, "无效筛选或页码", 400)
				return
			}
			if r.URL.Path == "/api/series" {
				response, err = store.SeriesPage(allowed, query.Get("q"), 24, (page-1)*24)
			} else {
				var exclude int64
				if query.Has("excludeList") {
					if !currentUser(r).Admin {
						http.Error(w, "需要管理员权限", 403)
						return
					}
					exclude, err = strconv.ParseInt(query.Get("excludeList"), 10, 64)
					if err != nil || exclude < 1 {
						http.Error(w, "无效书单", 400)
						return
					}
				}
				var shelf catalog.ShelfPage
				shelf, err = store.Shelf(catalog.ShelfFilter{Sort: query.Get("sort"), UserID: currentUser(r).ID, States: query["state"], ExcludeList: exclude, Libraries: allowed, Search: query.Get("q"), Series: query.Get("series"), Tags: query["tag"], ExcludedTags: query["excludeTag"], Limit: 24, Offset: (page - 1) * 24})
				for i, item := range shelf.Items {
					if book, found := lib.Lookup(item.ID); found && book.LibraryID == item.LibraryID {
						shelf.Items[i].Source = book.Source
					}
				}
				response = shelf
			}
		}
		if errors.Is(err, catalog.ErrReadState) || errors.Is(err, catalog.ErrShelfSort) {
			http.Error(w, err.Error(), 400)
			return
		}
		if err != nil {
			http.Error(w, "书架查询失败", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(response)
	}
	mux.HandleFunc("GET /api/shelf/cards", func(w http.ResponseWriter, r *http.Request) {
		ids := r.URL.Query()["id"]
		if len(ids) > 24 {
			http.Error(w, "每次最多读取 24 本书", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(lib.BookCards(ids, currentUser(r).CanRead))
	})
	mux.HandleFunc("GET /api/dashboard", handler)
	mux.HandleFunc("GET /api/history", handler)
	mux.HandleFunc("GET /api/series", handler)
	mux.HandleFunc("GET /api/shelf", handler)
	mux.HandleFunc("GET /api/shelf/revision", handler)
	mux.HandleFunc("GET /api/shelf/tags", handler)
}

func visibleLibraries(lib *catalog.Library, r *http.Request, filter string) ([]int64, error) {
	sources, err := lib.Sources()
	if err != nil {
		return nil, err
	}
	var allowed []int64
	user := currentUser(r)
	for _, source := range sources {
		if user.CanRead(source.ID) && (filter == "" || filter == strconv.FormatInt(source.ID, 10)) {
			allowed = append(allowed, source.ID)
		}
	}
	return allowed, nil
}

const (
	maxCatalogPage = 100_000_000
	maxHistoryPage = 10_000_000
)

func catalogPage(query url.Values) (int, bool) {
	return optionalPage(query, maxCatalogPage)
}

func optionalPage(query url.Values, maximum int) (int, bool) {
	if !query.Has("page") {
		return 1, true
	}
	return parsePage(query.Get("page"), maximum)
}

func parsePage(raw string, maximum int) (int, bool) {
	page, err := strconv.Atoi(raw)
	return page, err == nil && page >= 1 && page <= maximum
}
