package httpapi

import (
	"mangagopher/internal/catalog"
	"net/http"
	"strconv"
)

func groupLinks() []opdsLink {
	return []opdsLink{
		{Href: "/opds/v2/libraries/collections", Title: "系列合集", Type: opdsType, Rel: "subsection"},
		{Href: "/opds/v2/libraries/readlists", Title: "阅读列表", Type: opdsType, Rel: "subsection"},
	}
}

func registerOPDSGroups(mux *http.ServeMux, lib *catalog.Library, lists *catalog.ReadLists, collections *catalog.Collections) {
	for _, category := range groupLinks() {
		kind := category.Href[len("/opds/v2/libraries/"):]
		handler := func(w http.ResponseWriter, r *http.Request) {
			page, valid := catalogPage(r.URL.Query())
			if !valid {
				http.Error(w, "无效页码", 400)
				return
			}
			offset := (page - 1) * size
			title := category.Title
			total := 0
			nav := []opdsLink{}
			feed := map[string]any{}
			var groupID int64
			if raw := r.PathValue("group"); raw != "" {
				var err error
				groupID, err = strconv.ParseInt(raw, 10, 64)
				if err != nil || groupID <= 0 {
					http.NotFound(w, r)
					return
				}
			}
			user := currentUser(r)
			found := false
			addGroup := func(id int64, name string) {
				nav = append(nav, opdsLink{Title: name, Href: "/opds/v2/" + kind + "/" + strconv.FormatInt(id, 10), Type: opdsType, Rel: "subsection"})
			}
			if kind == "collections" {
				rows, err := visibleCollections(collections, lib, user.CanRead, groupID)
				if err != nil {
					http.Error(w, "无法读取合集", 500)
					return
				}
				for _, row := range rows {
					if groupID == 0 {
						addGroup(row.ID, row.Name)
						continue
					}
					found = true
					title = row.Name
					total = len(row.Series)
					sources, err := readableSources(lib, user)
					if err != nil {
						http.Error(w, "无法读取书库", 500)
						return
					}
					feed["navigation"] = collectionSeriesPage(row.Series, offset, publicLibraryKeys(sources))
					break
				}
			} else {
				scope, err := visibleLibraries(lib, r, "")
				if err != nil {
					http.Error(w, "无法读取书库", 500)
					return
				}
				rows, err := lists.Summaries(groupID, false, scope)
				if err != nil {
					http.Error(w, "无法读取书单", 500)
					return
				}
				for _, row := range rows {
					if groupID == 0 {
						addGroup(row.ID, row.Name)
						continue
					}
					found = true
					title, total = row.Name, row.Count
					ids, err := lists.MemberIDs(groupID, offset, false, scope)
					if err != nil {
						http.Error(w, "无法读取书单成员", 500)
						return
					}
					books := make([]publication, 0, len(ids))
					for _, id := range ids {
						if book, ok := lib.Lookup(id); ok && user.CanRead(book.LibraryID) {
							books = append(books, opdsBook(book, user.Download))
						}
					}
					feed["publications"] = books
					break
				}
			}
			if groupID != 0 && !found {
				http.NotFound(w, r)
				return
			}
			if groupID == 0 {
				total = len(nav)
				feed["navigation"] = nav[min(offset, total):min(offset+size, total)]
			}
			writeOPDSPage(w, r, title, "", page, total, feed, nil)
		}
		mux.HandleFunc("GET "+category.Href, handler)
		mux.HandleFunc("GET /opds/v2/"+kind+"/{group}", handler)
	}
}

func collectionSeriesPage(series []catalog.SeriesRef, offset int, keys map[int64]string) []opdsLink {
	series = series[min(offset, len(series)):min(offset+size, len(series))]
	links := make([]opdsLink, 0, len(series))
	for _, member := range series {
		if key, ok := keys[member.LibraryID]; ok {
			links = append(links, opdsSeriesLink(key, member))
		}
	}
	return links
}
