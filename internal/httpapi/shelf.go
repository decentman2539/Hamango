package httpapi

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hamango/internal/archive"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
)

const maxTagFilters = 64
const maxSourceFilters = 24

// Match the published slash-separated path exactly. Cleaning a client path
// could silently select a different book or broaden a scan to the whole root.
func validLibraryPath(value string) bool {
	if value == "." || !fs.ValidPath(value) || strings.ContainsAny(value, "\\\x00") {
		return false
	}
	if len(value) >= 2 && value[1] == ':' {
		c := value[0]
		return !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z')
	}
	return true
}

func registerShelf(mux routes, lib *catalog.Library, store *catalog.Tags, covers *reader.Covers) {
	registerWorkSeries(mux, lib, store)
	registerSeriesMetadata(mux, lib, store)
	registerSeriesDownload(mux, lib, store)
	mux.HandleFunc("GET /api/books/{id}/recommendations", func(w http.ResponseWriter, r *http.Request) {
		defer covers.BeginForeground(150 * time.Millisecond)()
		limit := 8
		if q := r.URL.Query(); q.Has("limit") {
			n, err := strconv.Atoi(q.Get("limit"))
			if err != nil || n < 1 || n > 24 {
				http.Error(w, "推荐数量应为 1 到 24", http.StatusBadRequest)
				return
			}
			limit = n
		}
		user := currentUser(r)
		started := time.Now()
		items, err := store.Recommendations(r.Context(), lib, r.PathValue("id"), user.ID, user.CanRead, limit)
		obs.Note(r.Context(), obs.Elapsed("query_ms", started), slog.Int("items", len(items)))
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			obs.Fail(w, err, "无法读取推荐漫画", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		writeJSON(w, r, items, true)
	})
	epoch := time.Now().UnixNano()
	handler := func(w http.ResponseWriter, r *http.Request) {
		defer covers.BeginForeground(150 * time.Millisecond)()
		started := time.Now()
		query, parseErr := url.ParseQuery(r.URL.RawQuery)
		if parseErr != nil {
			http.Error(w, "无效查询参数", 400)
			return
		}
		if query.Has("source") {
			if r.URL.Path != "/api/books" || len(query["library"]) != 1 || !catalog.ValidLibraryID(query.Get("library")) || len(query["source"]) > maxSourceFilters {
				http.Error(w, "按路径查询须指定一个书库，每次最多 24 条路径", 400)
				return
			}
			for _, source := range query["source"] {
				if !validLibraryPath(source) {
					http.Error(w, "无效的卷册相对路径", 400)
					return
				}
			}
			obs.Note(r.Context(), slog.Int("source_count", len(query["source"])))
			w.Header().Set("Cache-Control", "private, no-store")
		}
		allowed, err := visibleLibraries(lib, r, query.Get("library"))
		if err != nil {
			obs.Fail(w, err, "无法读取书库", 500)
			return
		}
		if r.URL.Path == "/api/series" || (r.URL.Path == "/api/books" && !query.Has("excludeList") && !query.Has("expand") && !query.Has("source")) {
			user := currentUser(r).ID
			revision, e := store.ShelfRevision(user)
			if e != nil {
				obs.Fail(w, e, "无法读取书架版本", 500)
				return
			}
			// A validator belongs to this account, access scope and exact page.
			stamp := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%v/%d/%s", epoch, user, allowed, revision, r.URL.RequestURI())))
			tag := fmt.Sprintf(`W/"%x"`, stamp)
			w.Header().Set("ETag", tag)
			w.Header().Set("Cache-Control", "private, no-store")
			if r.Header.Get("If-None-Match") == tag {
				obs.Note(r.Context(), slog.String("cache", "validated"))
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		if len(allowed) == 1 {
			obs.Note(r.Context(), slog.String("library_id", allowed[0]))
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
			dashboard.Books, err = store.RecentCards(user, allowed, false)
			if err == nil {
				dashboard.Series, err = store.RecentCards(user, allowed, true)
			}
			if err == nil {
				dashboard.Recent, err = store.ReadingCards(user, allowed, false, 12, 0)
			}
			if err == nil {
				dashboard.Continue, err = store.ReadingCards(user, allowed, true, 12, 0)
			}
			response = dashboard
		case "/api/me/history":
			offset, size, valid := gridPage(query, maxHistoryPage)
			if !valid {
				http.Error(w, "无效页码", 400)
				return
			}
			var cards []catalog.ReadingCard
			cards, err = store.ReadingCards(currentUser(r).ID, allowed, false, size+1, offset)
			response = map[string]any{"items": cards[:min(len(cards), size)], "hasNext": len(cards) > size}
		case "/api/shelf/writers":
			w.Header().Set("Cache-Control", "private, no-store")
			response, err = store.WriterSuggestions(r.Context(), allowed, query.Get("series"), query.Get("q"))
		case "/api/shelf/publishers":
			w.Header().Set("Cache-Control", "private, no-store")
			response, err = store.PublisherSuggestions(r.Context(), allowed, query.Get("series"), query.Get("q"))
		case "/api/shelf/release-years":
			w.Header().Set("Cache-Control", "private, no-store")
			response, err = store.ShelfReleaseYears(r.Context(), allowed, query.Get("series"))
		case "/api/shelf/age-ratings":
			w.Header().Set("Cache-Control", "private, no-store")
			response, err = store.ShelfAgeRatings(r.Context(), allowed, query.Get("series"))
		case "/api/shelf/creators":
			w.Header().Set("Cache-Control", "private, no-store")
			response, err = store.ShelfCreators(r.Context(), allowed, query.Get("series"))
		case "/api/shelf/genres":
			w.Header().Set("Cache-Control", "private, no-store")
			response, err = store.ShelfGenres(r.Context(), allowed, query.Get("series"))
		case "/api/shelf/languages":
			w.Header().Set("Cache-Control", "private, no-store")
			response, err = store.ShelfLanguages(r.Context(), allowed, query.Get("series"))
		case "/api/shelf/tags":
			w.Header().Set("Cache-Control", "private, no-store")
			if query.Get("order") == "popular" {
				response, err = store.PopularTags(r.Context(), allowed, query.Get("series"), query.Get("q"), query.Get("after"), 24)
			} else {
				response, err = store.ShelfTags(r.Context(), allowed, query.Get("series"), query.Get("q"), query.Get("after"), 24)
			}
		default:
			offset, size, valid := gridPage(query, maxCatalogPage)

			if len(query["tag"])+len(query["excludeTag"]) > maxTagFilters {
				http.Error(w, fmt.Sprintf("包含和排除合计最多可选 %d 个标签", maxTagFilters), http.StatusBadRequest)
				return
			}
			if !valid || len(query["state"]) > 3 || len(query["genre"]) > 64 || len(query["creator"]) > 64 {
				http.Error(w, "无效筛选或页码", 400)
				return
			}
			complete := query.Get("complete")
			if complete != "" && complete != "true" && complete != "false" {
				http.Error(w, "无效收齐状态", http.StatusBadRequest)
				return
			}

			initial := ""
			if r.URL.Path == "/api/series" {
				initial = query.Get("initial")
				if initial != "" && initial != "#" && (len(initial) != 1 || initial[0] < 'A' || initial[0] > 'Z') {
					http.Error(w, "无效首字母", http.StatusBadRequest)
					return
				}
			}

			filter := catalog.ShelfFilter{
				IncludeProgress: true,
				Initial:         initial, Complete: complete, AnyGenres: query["genre"], ReleaseYears: query["releaseYear"], AgeRating: query.Get("ageRating"), Language: query.Get("language"), Publisher: query.Get("publisher"),
				SeriesStatuses: query["seriesStatus"], Sort: query.Get("sort"), Format: query.Get("format"), Writer: query.Get("writer"),
				Libraries: allowed, Search: query.Get("q"), UserID: currentUser(r).ID,
				States: query["state"], Tags: query["tag"], ExcludedTags: query["excludeTag"], Limit: size, Offset: offset,
			}
			for _, token := range query["creator"] {
				role, name, ok := strings.Cut(token, ":")
				if !ok || !archive.ValidCreatorRole(role) || strings.TrimSpace(name) == "" {
					http.Error(w, "无效创作者筛选", http.StatusBadRequest)
					return
				}
				filter.AnyCreators = append(filter.AnyCreators, archive.Creator{Role: role, Name: name})
			}

			if query.Has("collection") {
				id, err := strconv.ParseInt(query.Get("collection"), 10, 64)
				if err != nil || id < 1 {
					http.Error(w, "无效合集编号", 400)
					return
				}
				filter.CollectionID = id
			}
			if query.Has("readList") {
				id, err := strconv.ParseInt(query.Get("readList"), 10, 64)
				if err != nil || id < 1 {
					http.Error(w, "无效书单编号", 400)
					return
				}
				filter.ReadListID = id
			}
			if r.URL.Path == "/api/series" {
				filter.Mixed = query.Get("mixed") == "true"
				response, err = store.FilteredSeriesPage(r.Context(), filter)
			} else {
				expand := query.Get("expand")
				if expand != "" && expand != "metadata" {
					http.Error(w, "无效的卷册展开选项", 400)
					return
				}
				var exclude int64
				if query.Has("excludeList") {
					exclude, err = strconv.ParseInt(query.Get("excludeList"), 10, 64)
					if err != nil || exclude < 1 {
						http.Error(w, "无效书单", 400)
						return
					}
				}
				var shelf catalog.ShelfPage
				filter.ExcludeList = exclude
				filter.Series = query.Get("series")
				filter.Sources = query["source"]
				shelf, err = store.Shelf(r.Context(), filter)
				if err == nil {
					obs.Note(r.Context(), slog.Int("items", len(shelf.Items)), slog.Bool("metadata", expand == "metadata"))
					response, err = shelfBooks(r, lib, store, shelf, expand == "metadata")
				}
			}
		}
		obs.Note(r.Context(), obs.Elapsed("query_ms", started))
		if errors.Is(err, errSourceChanged) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if errors.Is(err, catalog.ErrReadState) || errors.Is(err, catalog.ErrShelfSort) || errors.Is(err, catalog.ErrShelfFormat) || errors.Is(err, catalog.ErrSeriesStatus) || errors.Is(err, catalog.ErrSeriesAgeRating) || errors.Is(err, catalog.ErrReleaseYear) {
			http.Error(w, err.Error(), 400)
			return
		}
		if err != nil {
			obs.Fail(w, err, "书架查询失败", 500)
			return
		}
		writeJSON(w, r, response, r.URL.Path == "/api/series" || r.URL.Path == "/api/books" || r.URL.Path == "/api/dashboard")
	}
	mux.HandleFunc("GET /api/shelf/cards", func(w http.ResponseWriter, r *http.Request) {
		ids := r.URL.Query()["id"]
		if len(ids) > 24 {
			http.Error(w, "每次最多读取 24 本书", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, lib.BookCards(ids, currentUser(r).CanRead))
	})
	mux.HandleFunc("GET /api/dashboard", handler)
	mux.HandleFunc("GET /api/me/history", handler)
	mux.HandleFunc("GET /api/series", handler)
	mux.HandleFunc("GET /api/books", handler)
	mux.HandleFunc("GET /api/shelf/tags", handler)
	mux.HandleFunc("GET /api/shelf/writers", handler)
	mux.HandleFunc("GET /api/shelf/publishers", handler)
	mux.HandleFunc("GET /api/shelf/languages", handler)
	mux.HandleFunc("GET /api/shelf/genres", handler)
	mux.HandleFunc("GET /api/shelf/creators", handler)
	mux.HandleFunc("GET /api/shelf/age-ratings", handler)
	mux.HandleFunc("GET /api/shelf/release-years", handler)
}

func visibleLibraries(lib *catalog.Library, r *http.Request, filter string) ([]string, error) {
	sources, err := readableSources(lib, currentUser(r))
	if err != nil {
		return nil, err
	}
	return libraryScope(sources, filter), nil
}

func libraryScope(sources []catalog.Source, filter string) []string {
	var allowed []string
	for _, source := range sources {
		if filter == "" || filter == source.ID {
			allowed = append(allowed, source.ID)
		}
	}
	return allowed
}

const (
	maxCatalogPage  = 100_000_000
	maxHistoryPage  = 10_000_000
	defaultGridSize = 24
	maxGridSize     = catalog.MaxShelfPageSize
)

// Grid clients request the visible capacity. Fixed batches (e.g. search
// carousels and volume pickers) omit pageSize and retain their original stride.
func gridPage(query url.Values, maximum int) (offset, size int, valid bool) {
	page, ok := optionalPage(query, maximum)
	if !ok {
		return 0, 0, false
	}
	size = defaultGridSize
	if values, supplied := query["pageSize"]; supplied {
		size, ok = parsePage(query.Get("pageSize"), maxGridSize)
		if len(values) != 1 || !ok {
			return 0, 0, false
		}
	}
	if page > math.MaxInt/size {
		return 0, 0, false
	}
	return (page - 1) * size, size, true
}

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

var errSourceChanged = errors.New("卷册路径已变化，请重新查询")

func shelfBooks(r *http.Request, lib *catalog.Library, store *catalog.Tags, shelf catalog.ShelfPage, expand bool) (any, error) {
	var books []catalog.Book
	var ids []string
	if expand {
		books = make([]catalog.Book, 0, len(shelf.Items))
		ids = make([]string, 0, len(shelf.Items))
	}
	for i, item := range shelf.Items {
		book, ok := lib.Lookup(item.ID)
		visible := ok && book.LibraryID == item.LibraryID
		if item.Source != "" && (!visible || item.Source != book.Source) {
			return nil, errSourceChanged
		}
		if !visible {
			continue
		}
		if expand {
			ids = append(ids, book.ID)
			books = append(books, book)
		} else {
			shelf.Items[i].Source = book.Source
		}
	}
	if !expand {
		return shelf, nil
	}
	tags, err := store.VolumeTags(r.Context(), ids)
	if err != nil {
		return nil, err
	}
	for i, b := range books {
		books[i].Tags = tags[b.ID]
		if books[i].Tags == nil {
			books[i].Tags = []string{}
		}
	}
	return map[string]any{"items": books, "total": shelf.Total}, nil
}
