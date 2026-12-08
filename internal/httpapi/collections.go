package httpapi

import (
	"encoding/json"
	"errors"
	"mangagopher/internal/catalog"
	"net/http"
	"strconv"
)

func knownSeries(lib *catalog.Library) map[catalog.SeriesRef]bool {
	known := map[catalog.SeriesRef]bool{}
	for _, b := range lib.List() {
		known[catalog.SeriesRef{LibraryID: b.LibraryID, Series: b.Series}] = true
	}
	return known
}

func visibleCollections(store *catalog.Collections, lib *catalog.Library, canRead func(int64) bool) ([]catalog.Collection, error) {
	rows, err := store.All()
	if err != nil || canRead == nil {
		return rows, err
	}
	known := knownSeries(lib)
	visible := rows[:0]
	for _, c := range rows {
		members := c.Series[:0]
		for _, s := range c.Series {
			if canRead(s.LibraryID) && known[s] {
				members = append(members, s)
			}
		}
		if len(members) > 0 {
			c.Series = members
			visible = append(visible, c)
		}
	}
	return visible, nil
}

func registerCollections(mux *http.ServeMux, store *catalog.Collections, lib *catalog.Library) {
	mux.HandleFunc("GET /api/collections", func(w http.ResponseWriter, r *http.Request) {
		user := currentUser(r)
		canRead := user.CanRead
		if user.Admin {
			canRead = nil
		}
		rows, err := visibleCollections(store, lib, canRead)
		if err != nil {
			http.Error(w, "无法读取合集", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(rows)
	})
	writeError := func(w http.ResponseWriter, err error) {
		switch {
		case errors.Is(err, catalog.ErrInvalidList):
			http.Error(w, err.Error(), 400)
		case errors.Is(err, catalog.ErrStaleList):
			http.Error(w, err.Error(), 409)
		default:
			http.Error(w, "无法保存合集", 500)
		}
	}
	mux.HandleFunc("POST /api/collections", func(w http.ResponseWriter, r *http.Request) {
		var c catalog.Collection
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&c) != nil || c.Series == nil {
			http.Error(w, "无效合集", 400)
			return
		}
		known := knownSeries(lib)
		for _, s := range c.Series {
			if !known[s] {
				http.Error(w, "系列已移出书库", 400)
				return
			}
		}
		if err := store.Save(&c); err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(c)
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
