package httpapi

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"mangagopher/internal/archive"
	"mangagopher/internal/catalog"
)

type mihonPage struct {
	FileName  string `json:"fileName"`
	Number    int    `json:"number"`
	MediaType string `json:"mediaType"`
}

// Mihon strips /api/v1 when it opens an item in the browser.
func registerMihonBrowserLinks(mux *http.ServeMux) {
	mux.HandleFunc("GET /books/{id}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/#/book/"+url.PathEscape(r.PathValue("id")), http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("GET /readlists/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/#/readlists/"+strconv.FormatInt(id, 10), http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("GET /series/{id}", func(w http.ResponseWriter, r *http.Request) {
		ref, ok := mihonSeriesRef(r.PathValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		target := "/#/library/" + strconv.FormatInt(ref.LibraryID, 10) + "/series/" + url.PathEscape(ref.Series)
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
	})
}

func registerMihonPages(mux *http.ServeMux, lib *catalog.Library, servePage http.HandlerFunc) {
	mux.HandleFunc("GET /api/v1/books/{id}/pages", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) || strings.EqualFold(filepath.Ext(book.Path), ".epub") {
			http.NotFound(w, r)
			return
		}
		pages := make([]mihonPage, 0, book.Pages)
		if archive.IsPDF(book.Path) {
			for n := 1; n <= book.Pages; n++ {
				pages = append(pages, mihonPage{Number: n, FileName: strconv.Itoa(n) + ".jpg", MediaType: "image/jpeg"})
			}
		} else {
			volume, err := archive.Open(book.Path)
			if err != nil {
				http.Error(w, "无法读取卷册页列表", http.StatusInternalServerError)
				return
			}
			defer volume.Close()
			for i, page := range volume.Pages {
				pages = append(pages, mihonPage{Number: i + 1, FileName: page.Name, MediaType: archive.ImageType(page.Name)})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(pages)
	})
	mux.HandleFunc("GET /api/v1/books/{id}/pages/{page}", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || strings.EqualFold(filepath.Ext(book.Path), ".epub") {
			http.NotFound(w, r)
			return
		}
		servePage(w, r)
	})
}

const (
	mihonSeriesListPath = "/api/v1/series/list"
	mihonBooksListPath  = "/api/v1/books/list"
	mihonPageSize       = 24
)

func registerMihonSeries(mux *http.ServeMux, lib *catalog.Library, store *catalog.Tags) {
	if store != nil {
		registerMihonOptions(mux, lib, store)
	}
	mux.HandleFunc("GET /api/v1/libraries", func(w http.ResponseWriter, r *http.Request) {
		sources, err := lib.Sources()
		if err != nil {
			http.Error(w, "无法读取书库", 500)
			return
		}
		type library struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		result := make([]library, 0, len(sources))
		for _, source := range sources {
			if currentUser(r).CanRead(source.ID) {
				result = append(result, library{ID: strconv.FormatInt(source.ID, 10), Name: source.Name})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result)
	})

	mux.HandleFunc("GET /api/v1/books/{id}", func(w http.ResponseWriter, r *http.Request) {
		book, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !currentUser(r).CanRead(book.LibraryID) || strings.EqualFold(filepath.Ext(book.Path), ".epub") {
			http.NotFound(w, r)
			return
		}
		ref := catalog.SeriesRef{LibraryID: book.LibraryID, Series: book.Series}
		detail, err := store.Detail(book)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "无法读取卷册详情", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(mihonBookDTO(detail.Book, mihonSeriesID(ref), detail.Position))
	})

	mux.HandleFunc("POST "+mihonBooksListPath, func(w http.ResponseWriter, r *http.Request) {
		filter, ok := mihonListFilter(w, r, lib, true)
		if !ok {
			return
		}
		result, err := store.Shelf(r.Context(), filter)
		if err != nil {
			http.Error(w, "无法读取卷册", 500)
			return
		}
		ids := make([]string, 0, len(result.Items))
		for _, item := range result.Items {
			ids = append(ids, item.ID)
		}
		content, err := mihonBooksByID(r, lib, store, ids)
		if err != nil {
			http.Error(w, "无法读取分卷顺序", 500)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(mihonPagination(content, result.Total, filter.Offset, filter.Limit))
	})
	mux.HandleFunc("POST "+mihonSeriesListPath, func(w http.ResponseWriter, r *http.Request) {
		filter, ok := mihonListFilter(w, r, lib, false)
		if !ok {
			return
		}

		result, err := store.FilteredSeriesPage(r.Context(), filter)
		if err != nil {
			http.Error(w, "无法读取系列", 500)
			return
		}
		content := make([]map[string]any, 0, len(result.Items))
		for _, item := range result.Items {
			itemDTO, err := mihonSeriesDetails(r, lib, store, item.SeriesRef)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				http.Error(w, "无法读取系列元数据", http.StatusInternalServerError)
				return
			}
			content = append(content, itemDTO)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(mihonPagination(content, result.Total, filter.Offset, filter.Limit))
	})
	for _, endpoint := range []string{"GET /api/v1/series/{id}", "GET /api/v1/series/{id}/books"} {
		mux.HandleFunc(endpoint, func(w http.ResponseWriter, r *http.Request) {
			ref, ok := mihonSeriesRef(r.PathValue("id"))
			if !ok || !currentUser(r).CanRead(ref.LibraryID) {
				http.NotFound(w, r)
				return
			}
			if !strings.HasSuffix(r.URL.Path, "/books") {
				item, err := mihonSeriesDetails(r, lib, store, ref)
				if errors.Is(err, sql.ErrNoRows) {
					http.NotFound(w, r)
					return
				}
				if err != nil {
					http.Error(w, "无法读取系列元数据", http.StatusInternalServerError)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(item)
				return
			}
			ids, err := store.SeriesVolumeIDs(r.Context(), ref)
			if err != nil {
				http.Error(w, "无法读取系列", http.StatusInternalServerError)
				return
			}
			if len(ids) == 0 {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			books, err := mihonBooksByID(r, lib, store, ids)
			if err != nil {
				http.Error(w, "无法读取分卷", http.StatusInternalServerError)
				return
			}
			json.NewEncoder(w).Encode(mihonPagination(books, len(books), 0, len(books)))
		})
	}

}

func mihonBooksByID(r *http.Request, lib *catalog.Library, store *catalog.Tags, ids []string) ([]mihonBook, error) {
	content := make([]mihonBook, 0, len(ids))
	positions := make(map[catalog.SeriesRef]map[string]int)
	for _, id := range ids {
		book, ok := lib.Lookup(id)
		if !ok || !currentUser(r).CanRead(book.LibraryID) || strings.EqualFold(filepath.Ext(book.Path), ".epub") {
			continue
		}
		ref := catalog.SeriesRef{LibraryID: book.LibraryID, Series: book.Series}
		order, ok := positions[ref]
		if !ok {
			ids, err := store.SeriesVolumeIDs(r.Context(), ref)
			if err != nil {
				return nil, err
			}
			order = make(map[string]int, len(ids))
			for i, id := range ids {
				order[id] = i + 1
			}
			positions[ref] = order
		}
		if index := order[book.ID]; index > 0 {
			content = append(content, mihonBookDTO(book, mihonSeriesID(ref), index))
		}
	}
	visibleIDs := make([]string, 0, len(content))
	for _, book := range content {
		visibleIDs = append(visibleIDs, book.ID)
	}
	tags, err := store.VolumeTags(r.Context(), visibleIDs)
	if err != nil {
		return nil, err
	}
	for i := range content {
		content[i].Metadata.Tags = append([]string{}, tags[content[i].ID]...)
	}

	return content, nil
}

func mihonListFilter(w http.ResponseWriter, r *http.Request, lib *catalog.Library, books bool) (catalog.ShelfFilter, bool) {
	page := 0
	if raw := r.URL.Query().Get("page"); raw != "" {
		var err error
		page, err = strconv.Atoi(raw)
		if err != nil || page < 0 || page >= maxCatalogPage {
			http.Error(w, "无效页码", 400)
			return catalog.ShelfFilter{}, false
		}
	}
	type operator struct {
		Operator string `json:"operator"`
		Value    string `json:"value"`
	}
	type authorOperator struct {
		Operator string      `json:"operator"`
		Value    mihonAuthor `json:"value"`
	}
	type condition struct {
		Author       *authorOperator `json:"author"`
		Genre        *operator       `json:"genre"`
		Publisher    *operator       `json:"publisher"`
		CollectionID *operator       `json:"collectionId"`
		Tag          *operator       `json:"tag"`
		ReadStatus   *operator       `json:"readStatus"`
		SeriesStatus *operator       `json:"seriesStatus"`
		Deleted      *operator       `json:"deleted"`
		LibraryID    *operator       `json:"libraryId"`
		AnyOf        []condition     `json:"anyOf"`
	}
	var query struct {
		Search         string  `json:"search"`
		FullTextSearch *string `json:"fullTextSearch"`
		Condition      struct {
			AllOf []condition `json:"allOf"`
		} `json:"condition"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&query); err != nil {
		http.Error(w, "不支持的筛选", 400)
		return catalog.ShelfFilter{}, false
	}
	sort := "name-asc"
	sortParam := r.URL.Query().Get("sort")
	if books {
		sortParam = strings.Replace(sortParam, "metadata.title,", "metadata.titleSort,", 1)
	}
	switch sortParam {
	case "", "metadata.titleSort,asc", "relevance,asc", "relevance,desc":
	case "random,asc", "random,desc":
		if books {
			http.Error(w, "不支持的排序", 400)
			return catalog.ShelfFilter{}, false
		}
		sort = "random"
	case "collection.number,asc":
		sort = "collection"
	case "metadata.titleSort,desc":
		sort = "name-desc"
	case "createdDate,asc":
		sort = "added-asc"
	case "createdDate,desc":
		sort = "added-desc"
	case "lastModifiedDate,asc":
		sort = "updated-asc"
	case "lastModifiedDate,desc":
		sort = "updated-desc"
	default:
		http.Error(w, "不支持的排序", 400)
		return catalog.ShelfFilter{}, false
	}
	allowed, err := visibleLibraries(lib, r, "")
	if err != nil {
		http.Error(w, "无法读取书库", 500)
		return catalog.ShelfFilter{}, false
	}
	var collectionID int64
	var statuses, states, tags, publishers, writers, genres []string
	for _, term := range query.Condition.AllOf {
		if term.CollectionID != nil {
			id, err := strconv.ParseInt(term.CollectionID.Value, 10, 64)
			if books || collectionID != 0 || err != nil || id <= 0 || term.CollectionID.Operator != "is" || term.Deleted != nil || term.LibraryID != nil || term.SeriesStatus != nil || term.ReadStatus != nil || term.Tag != nil || term.Genre != nil || term.Publisher != nil || term.Author != nil || term.AnyOf != nil {
				http.Error(w, "无效合集筛选", 400)
				return catalog.ShelfFilter{}, false
			}
			collectionID = id
			continue
		}
		if term.Deleted != nil && term.Deleted.Operator == "isFalse" && term.LibraryID == nil && term.SeriesStatus == nil && term.ReadStatus == nil && term.Tag == nil && term.Genre == nil && term.Publisher == nil && term.Author == nil && term.AnyOf == nil {
			continue
		}
		alternatives := term.AnyOf
		if (term.LibraryID != nil || term.SeriesStatus != nil || term.ReadStatus != nil || term.Tag != nil || term.Genre != nil || term.Publisher != nil || term.Author != nil) && alternatives == nil {
			alternatives = []condition{term}
		}
		if term.Deleted != nil || len(alternatives) == 0 {
			http.Error(w, "不支持的筛选", 400)
			return catalog.ShelfFilter{}, false
		}
		if alternatives[0].Author != nil {
			if len(writers) != 0 || (term.AnyOf != nil && (term.LibraryID != nil || term.SeriesStatus != nil || term.ReadStatus != nil || term.Tag != nil || term.Genre != nil || term.Publisher != nil || term.Author != nil)) {
				http.Error(w, "不支持的作者筛选", 400)
				return catalog.ShelfFilter{}, false
			}
			for _, option := range alternatives {
				if option.Author == nil || option.Author.Operator != "is" || option.Author.Value.Role != "writer" || strings.TrimSpace(option.Author.Value.Name) == "" || option.Genre != nil || option.Publisher != nil || option.Tag != nil || option.LibraryID != nil || option.SeriesStatus != nil || option.ReadStatus != nil || option.CollectionID != nil || option.Deleted != nil || option.AnyOf != nil {
					http.Error(w, "无效作者筛选", 400)
					return catalog.ShelfFilter{}, false
				}
				writers = append(writers, option.Author.Value.Name)
			}
			continue
		}

		if alternatives[0].Tag != nil {
			if len(tags) != 0 || (term.AnyOf != nil && (term.LibraryID != nil || term.SeriesStatus != nil || term.ReadStatus != nil || term.Tag != nil || term.Genre != nil || term.Publisher != nil || term.Author != nil)) {
				http.Error(w, "不支持的标签筛选", 400)
				return catalog.ShelfFilter{}, false
			}
			for _, option := range alternatives {
				if option.Genre != nil || option.Publisher != nil || option.Author != nil || option.Tag == nil || option.Tag.Operator != "is" || strings.TrimSpace(option.Tag.Value) == "" || option.LibraryID != nil || option.SeriesStatus != nil || option.ReadStatus != nil || option.CollectionID != nil || option.Deleted != nil || option.AnyOf != nil {
					http.Error(w, "无效标签筛选", 400)
					return catalog.ShelfFilter{}, false
				}
				tags = append(tags, option.Tag.Value)
			}
			continue
		}

		if alternatives[0].Genre != nil {
			if books || len(genres) != 0 || (term.AnyOf != nil && (term.LibraryID != nil || term.SeriesStatus != nil || term.ReadStatus != nil || term.Tag != nil || term.Genre != nil || term.Publisher != nil || term.Author != nil)) {
				http.Error(w, "不支持的题材筛选", 400)
				return catalog.ShelfFilter{}, false
			}
			for _, option := range alternatives {
				if option.Tag != nil || option.Author != nil || option.Publisher != nil || option.Genre == nil || option.Genre.Operator != "is" || strings.TrimSpace(option.Genre.Value) == "" || option.LibraryID != nil || option.SeriesStatus != nil || option.ReadStatus != nil || option.CollectionID != nil || option.Deleted != nil || option.AnyOf != nil {
					http.Error(w, "无效题材筛选", 400)
					return catalog.ShelfFilter{}, false
				}
				genres = append(genres, option.Genre.Value)
			}
			continue
		}

		if alternatives[0].Publisher != nil {
			if books || len(publishers) != 0 || (term.AnyOf != nil && (term.LibraryID != nil || term.SeriesStatus != nil || term.ReadStatus != nil || term.Tag != nil || term.Genre != nil || term.Publisher != nil || term.Author != nil)) {
				http.Error(w, "不支持的出版社筛选", 400)
				return catalog.ShelfFilter{}, false
			}
			for _, option := range alternatives {
				if option.Tag != nil || option.Author != nil || option.Genre != nil || option.Publisher == nil || option.Publisher.Operator != "is" || strings.TrimSpace(option.Publisher.Value) == "" || option.LibraryID != nil || option.SeriesStatus != nil || option.ReadStatus != nil || option.CollectionID != nil || option.Deleted != nil || option.AnyOf != nil {
					http.Error(w, "无效出版社筛选", 400)
					return catalog.ShelfFilter{}, false
				}
				publishers = append(publishers, option.Publisher.Value)
			}
			continue
		}

		if alternatives[0].ReadStatus != nil {
			if len(states) != 0 || (term.AnyOf != nil && (term.LibraryID != nil || term.SeriesStatus != nil || term.ReadStatus != nil || term.Tag != nil || term.Genre != nil || term.Publisher != nil || term.Author != nil)) {
				http.Error(w, "不支持的阅读状态筛选", 400)
				return catalog.ShelfFilter{}, false
			}
			for _, option := range alternatives {
				if option.ReadStatus == nil || option.ReadStatus.Operator != "is" || option.LibraryID != nil || option.SeriesStatus != nil || option.CollectionID != nil || option.Deleted != nil || option.AnyOf != nil || option.Tag != nil || option.Genre != nil || option.Publisher != nil || option.Author != nil {
					http.Error(w, "无效阅读状态筛选", 400)
					return catalog.ShelfFilter{}, false
				}
				switch option.ReadStatus.Value {
				case "UNREAD":
					states = append(states, "unread")
				case "IN_PROGRESS":
					states = append(states, "reading")
				case "READ":
					states = append(states, "read")
				default:
					http.Error(w, "无效阅读状态", 400)
					return catalog.ShelfFilter{}, false
				}
			}
			continue
		}
		if alternatives[0].SeriesStatus != nil {
			if books || len(statuses) != 0 || (term.AnyOf != nil && (term.LibraryID != nil || term.SeriesStatus != nil || term.ReadStatus != nil || term.Tag != nil || term.Genre != nil || term.Publisher != nil || term.Author != nil)) {
				http.Error(w, "不支持的系列状态筛选", 400)
				return catalog.ShelfFilter{}, false
			}
			for _, option := range alternatives {
				if option.SeriesStatus == nil || option.SeriesStatus.Operator != "is" || option.LibraryID != nil || option.CollectionID != nil || option.Deleted != nil || option.ReadStatus != nil || option.AnyOf != nil || option.Tag != nil || option.Genre != nil || option.Publisher != nil || option.Author != nil {
					http.Error(w, "无效系列状态筛选", 400)
					return catalog.ShelfFilter{}, false
				}
				switch option.SeriesStatus.Value {
				case "ONGOING", "ENDED", "ABANDONED", "HIATUS":
					statuses = append(statuses, option.SeriesStatus.Value)
				default:
					http.Error(w, "无效系列状态", 400)
					return catalog.ShelfFilter{}, false
				}
			}
			continue
		}
		if term.AnyOf != nil && (term.LibraryID != nil || term.SeriesStatus != nil || term.ReadStatus != nil || term.Tag != nil || term.Genre != nil || term.Publisher != nil || term.Author != nil) {
			http.Error(w, "不支持的筛选", 400)
			return catalog.ShelfFilter{}, false
		}
		selected := make(map[int64]bool, len(alternatives))
		for _, option := range alternatives {
			if option.LibraryID == nil || option.LibraryID.Operator != "is" || option.Deleted != nil || option.CollectionID != nil || option.SeriesStatus != nil || option.ReadStatus != nil || option.AnyOf != nil || option.Tag != nil || option.Genre != nil || option.Publisher != nil || option.Author != nil {
				http.Error(w, "不支持的筛选", 400)
				return catalog.ShelfFilter{}, false
			}
			id, err := strconv.ParseInt(option.LibraryID.Value, 10, 64)
			if err != nil || id < 1 {
				http.Error(w, "无效书库编号", 400)
				return catalog.ShelfFilter{}, false
			}
			selected[id] = true
		}
		allowed = slices.DeleteFunc(allowed, func(id int64) bool { return !selected[id] })
	}

	if sort == "collection" && collectionID == 0 {
		http.Error(w, "合集排序需要合集筛选", 400)
		return catalog.ShelfFilter{}, false
	}
	if books {
		if bookSort, ok := map[string]string{"name-asc": "title", "name-desc": "title-desc", "added-asc": "oldest", "added-desc": "newest"}[sort]; ok {
			sort = bookSort
		}
	}
	if query.FullTextSearch != nil {
		query.Search = *query.FullTextSearch
	}
	filter := catalog.ShelfFilter{AnyWriters: writers, Libraries: allowed, UserID: currentUser(r).ID, SeriesStatuses: statuses, AnyTags: tags, AnyPublishers: publishers, AnyGenres: genres, CollectionID: collectionID, Search: mihonSearchEscapes.Replace(query.Search), Sort: sort, Limit: mihonPageSize, Offset: page * mihonPageSize, PageImagesOnly: books}
	if books {
		filter.States = states
	} else {
		filter.SeriesReadStates = states
	}
	return filter, true
}

// Mihon escapes Lucene punctuation before sending its search term.
var mihonSearchEscapes = func() *strings.Replacer {
	const punctuation = `-+&|!(){}[]^"~*?:\/`
	pairs := make([]string, 0, 2*len(punctuation))
	for _, char := range punctuation {
		pairs = append(pairs, `\`+string(char), string(char))
	}
	return strings.NewReplacer(pairs...)
}()

func mihonPagination[T any](content []T, total, offset, size int) map[string]any {
	number, pages := 0, 0
	if size > 0 {
		number = offset / size
		pages = (total + size - 1) / size
	}
	return map[string]any{"content": content, "totalElements": total, "empty": len(content) == 0, "first": number == 0, "last": offset+size >= total, "number": number, "numberOfElements": len(content), "size": size, "totalPages": pages}
}

func mihonSeriesDetails(r *http.Request, lib *catalog.Library, store *catalog.Tags, ref catalog.SeriesRef) (map[string]any, error) {
	metadata, err := store.SeriesMetadata(ref)
	if err != nil {
		return nil, err
	}
	ids, err := store.SeriesVolumeIDs(r.Context(), ref)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, sql.ErrNoRows
	}
	volumeTags, err := store.VolumeTags(r.Context(), ids)
	if err != nil {
		return nil, err
	}
	tagSet := make(map[string]struct{})
	writers := make(map[string]bool)
	authors := []mihonAuthor{}
	modified, summary := "", ""
	for _, id := range ids {
		book, ok := lib.Lookup(id)
		if !ok || book.LibraryID != ref.LibraryID || book.Series != ref.Series {
			continue
		}
		for _, tag := range volumeTags[id] {
			tagSet[tag] = struct{}{}
		}

		modified = max(modified, book.Modified)
		if summary == "" {
			summary = book.Summary
		}
		name := strings.TrimSpace(book.Writer)
		key := strings.ToLower(name)
		if name != "" && !writers[key] {
			writers[key] = true
			authors = append(authors, mihonAuthor{Name: name, Role: "writer"})
		}
	}
	tags := make([]string, 0, len(tagSet))
	for tag := range tagSet {
		tags = append(tags, tag)
	}
	slices.Sort(tags)

	result := mihonSeriesDTO(ref, len(ids), modified, metadata)
	result["booksMetadata"] = map[string]any{"authors": authors, "tags": tags, "releaseDate": nil, "summary": summary, "summaryNumber": "", "created": "", "lastModified": modified}
	return result, nil
}

func mihonSeriesDTO(ref catalog.SeriesRef, volumes int, modified string, metadata catalog.SeriesMetadata) map[string]any {
	return map[string]any{
		"id": mihonSeriesID(ref), "libraryId": strconv.FormatInt(ref.LibraryID, 10), "name": ref.Series,
		"booksCount": volumes, "created": nil, "lastModified": nil, "fileLastModified": modified,
		"metadata": map[string]any{
			"status": metadata.Status, "created": nil, "lastModified": nil, "title": ref.Series, "titleSort": ref.Series,
			"summary": metadata.Summary, "summaryLock": false, "readingDirection": metadata.ReadingDirection, "readingDirectionLock": false,
			"publisher": metadata.Publisher, "publisherLock": false, "ageRating": metadata.AgeRating, "totalBookCount": metadata.TotalBookCount, "ageRatingLock": false,
			"language": metadata.Language, "languageLock": false, "genres": append([]string{}, metadata.Genres...), "genresLock": false, "tags": []string{}, "tagsLock": false,
		},
	}
}

type mihonBook struct {
	Number       int     `json:"number"`
	Created      *string `json:"created"`
	LastModified *string `json:"lastModified"`
	SizeBytes    int64   `json:"sizeBytes"`
	Size         string  `json:"size"`

	ID               string `json:"id"`
	SeriesID         string `json:"seriesId"`
	SeriesTitle      string `json:"seriesTitle"`
	LibraryID        string `json:"libraryId"`
	Name             string `json:"name"`
	FileLastModified string `json:"fileLastModified"`
	Media            struct {
		Status     string `json:"status"`
		MediaType  string `json:"mediaType"`
		PagesCount int    `json:"pagesCount"`
	} `json:"media"`
	Metadata struct {
		Title           string        `json:"title"`
		TitleLock       bool          `json:"titleLock"`
		Summary         string        `json:"summary"`
		SummaryLock     bool          `json:"summaryLock"`
		NumberLock      bool          `json:"numberLock"`
		NumberSortLock  bool          `json:"numberSortLock"`
		ReleaseDateLock bool          `json:"releaseDateLock"`
		AuthorsLock     bool          `json:"authorsLock"`
		Tags            []string      `json:"tags"`
		TagsLock        bool          `json:"tagsLock"`
		Number          string        `json:"number"`
		NumberSort      int           `json:"numberSort"`
		ReleaseDate     *string       `json:"releaseDate"`
		Authors         []mihonAuthor `json:"authors"`
	} `json:"metadata"`
}

type mihonAuthor struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

func mihonBookDTO(book catalog.Book, seriesID string, index int) mihonBook {
	result := mihonBook{ID: book.ID, SeriesID: seriesID, SeriesTitle: book.Series, LibraryID: strconv.FormatInt(book.LibraryID, 10), Name: book.Title, FileLastModified: book.Modified}
	result.Media.Status = "READY"
	result.Media.MediaType = archive.BookMediaType(book.Path)
	result.Media.PagesCount = book.Pages
	result.Metadata.Title = book.Title
	result.Metadata.Number = book.Number
	if result.Metadata.Number == "" {
		result.Metadata.Number = strconv.Itoa(index)
	}
	result.Metadata.NumberSort = index
	if book.ReleaseDate != "" {
		result.Metadata.ReleaseDate = &book.ReleaseDate
	}
	result.Metadata.Tags = append([]string{}, book.Tags...)
	result.Metadata.Summary = book.Summary
	result.SizeBytes = book.Bytes
	result.Size = strconv.FormatInt(book.Bytes, 10) + " B"
	result.Number = index
	result.Metadata.Authors = []mihonAuthor{}
	if name := strings.TrimSpace(book.Writer); name != "" {
		result.Metadata.Authors = append(result.Metadata.Authors, mihonAuthor{Name: name, Role: "writer"})
	}
	return result
}

func mihonSeriesID(ref catalog.SeriesRef) string {
	return strconv.FormatInt(ref.LibraryID, 10) + "-" + base64.RawURLEncoding.EncodeToString([]byte(ref.Series))
}

func mihonSeriesRef(value string) (catalog.SeriesRef, bool) {
	library, encoded, ok := strings.Cut(value, "-")
	id, idErr := strconv.ParseInt(library, 10, 64)
	name, nameErr := base64.RawURLEncoding.DecodeString(encoded)
	return catalog.SeriesRef{LibraryID: id, Series: string(name)}, ok && idErr == nil && id > 0 && nameErr == nil && len(name) > 0
}
