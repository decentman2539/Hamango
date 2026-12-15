package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"mangagopher/internal/catalog"
	obs "mangagopher/internal/observability"
)

func visibleCollections(store *catalog.Collections, lib *catalog.Library, canRead func(string) bool, id int64) ([]catalog.Collection, error) {
	return scopedCollections(store, lib, canRead, id, nil)
}

func scopedCollections(store *catalog.Collections, lib *catalog.Library, canRead func(string) bool, id int64, filtered map[int64]bool) ([]catalog.Collection, error) {
	rows, err := store.Matching(id)
	if err != nil || canRead == nil {
		return rows, err
	}
	known := lib.SeriesLookup()
	visible := rows[:0]
	for _, c := range rows {
		members := c.Series[:0]
		for _, s := range c.Series {
			if canRead(s.LibraryID) && known(s) {
				members = append(members, s)
			}
		}
		if len(members) > 0 {
			if filtered != nil {
				filtered[c.ID] = len(members) != len(c.Series)
			}
			c.Series = members
			visible = append(visible, c)
		}
	}
	return visible, nil
}

func filteredFolders(r *http.Request, store *catalog.Collections, lib *catalog.Library, tags *catalog.Tags, id int64, filter catalog.CollectionFilter) ([]catalog.Collection, error) {
	user := currentUser(r)
	canRead := user.CanRead
	if user.Admin {
		canRead = nil
	}
	rows, err := visibleCollections(store, lib, canRead, id)
	if err != nil {
		return nil, err
	}
	return tags.FilterFolders(r.Context(), rows, user.CanRead, filter, id != 0)
}

func registerCollections(mux routes, store *catalog.Collections, lib *catalog.Library, tags *catalog.Tags) {
	if store != nil {
		mux.HandleFunc("GET /api/v1/collections", func(w http.ResponseWriter, r *http.Request) {
			filtered := make(map[int64]bool)
			rows, err := scopedCollections(store, lib, currentUser(r).CanRead, 0, filtered)
			if err != nil {
				obs.Fail(w, err, "无法读取合集", 500)
				return
			}
			type collection struct {
				ID               string   `json:"id"`
				Name             string   `json:"name"`
				Ordered          bool     `json:"ordered"`
				SeriesIDs        []string `json:"seriesIds"`
				CreatedDate      string   `json:"createdDate"`
				LastModifiedDate string   `json:"lastModifiedDate"`
				Filtered         bool     `json:"filtered"`
			}
			content := make([]collection, 0, len(rows))
			for _, row := range rows {
				item := collection{ID: strconv.FormatInt(row.ID, 10), Name: row.Name, Ordered: true, SeriesIDs: make([]string, 0, len(row.Series)), Filtered: filtered[row.ID]}
				for _, ref := range row.Series {
					item.SeriesIDs = append(item.SeriesIDs, mihonSeriesID(ref))
				}
				content = append(content, item)
			}
			w.Header().Set("Content-Type", "application/json")
			encodeJSON(w, mihonPagination(content, len(content), 0, len(content)))
		})
	}

	mux.HandleFunc("GET /api/collections", func(w http.ResponseWriter, r *http.Request) {
		var id int64
		if r.URL.Query().Has("id") {
			parsed, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
			if err != nil || parsed < 1 {
				http.Error(w, "无效合集编号", 400)
				return
			}
			id = parsed
		}
		filter, ok := collectionSearch(w, r, tags)
		if !ok {
			return
		}
		rows, err := filteredFolders(r, store, lib, tags, id, filter)
		if err != nil {
			obs.Fail(w, err, "无法读取合集", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, rows)
	})
	mux.HandleFunc("GET /api/collections/summaries", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		library, series := query.Get("library"), query.Get("series")
		libraries, err := visibleLibraries(lib, r, library)
		if err != nil {
			obs.Fail(w, err, "无法读取书库", 500)
			return
		}
		result, err := store.ScopedSummaries(r.Context(), libraries, series)
		if err != nil {
			obs.Fail(w, err, "无法读取合集", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "private, no-store")
		encodeJSON(w, result)
	})
	writeError := func(w http.ResponseWriter, err error) {
		switch {
		case errors.Is(err, catalog.ErrInvalidList):
			http.Error(w, err.Error(), 400)
		case errors.Is(err, catalog.ErrStaleList):
			http.Error(w, err.Error(), 409)
		default:
			obs.Fail(w, err, "无法保存合集", 500)
		}
	}
	mux.HandleFunc("POST /api/collections", func(w http.ResponseWriter, r *http.Request) {
		var c catalog.Collection
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&c) != nil || c.Series == nil {
			http.Error(w, "无效合集", 400)
			return
		}
		known := lib.SeriesLookup()
		for _, s := range c.Series {
			if !known(s) {
				http.Error(w, "系列已移出书库", 400)
				return
			}
		}
		if err := store.Save(&c); err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, c)
	})
	mux.HandleFunc("DELETE /api/collections/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, e1 := strconv.ParseInt(r.PathValue("id"), 10, 64)
		revision, e2 := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
		if e1 != nil || e2 != nil {
			http.Error(w, "无效合集版本", 400)
			return
		}
		if err := store.Delete(id, revision); err != nil {
			writeError(w, err)
			return
		}
		w.WriteHeader(204)
	})
}
