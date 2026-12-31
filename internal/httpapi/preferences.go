package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"hamango/internal/access"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
)

var stableSeriesSorts = map[string]bool{
	"": true, "name-asc": true, "name-desc": true,
	"volumes-asc": true, "volumes-desc": true,
	"read-asc": true, "read-desc": true,
	"release-asc": true, "release-desc": true,
	"added-asc": true, "added-desc": true,
	"updated-asc": true, "updated-desc": true,
}

var stableVolumeSorts = map[string]bool{
	"series": true, "title": true, "title-desc": true,
	"oldest": true, "newest": true,
	"read-asc": true, "read-desc": true,
	"release-asc": true, "release-desc": true,
	"updated-asc": true, "updated-desc": true,
	"file-size-asc": true, "file-size-desc": true,
	"file-name-asc": true, "file-name-desc": true,
	"pages-asc": true, "pages-desc": true,
}

func readerPreferences(accounts *access.Accounts, progress *reader.Progress) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := requestUser(accounts, r)
		if err != nil {
			http.Error(w, "请登录", 401)
			return
		}
		switch r.Method {
		case http.MethodGet:
			preferences, err := progress.Preferences(user.ID)
			if err != nil {
				obs.Fail(w, err, "无法加载阅读设置", 500)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			encodeJSON(w, preferences)
		case http.MethodPut:
			var preferences reader.Preferences
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&preferences); err != nil {
				http.Error(w, "无效设置", 400)
				return
			}
			err := progress.SetPreferences(user.ID, preferences)
			if errors.Is(err, reader.ErrPreferences) {
				http.Error(w, err.Error(), 400)
				return
			}
			if err != nil {
				obs.Fail(w, err, "无法保存设置", 500)
				return
			}
			w.WriteHeader(204)
		default:
			w.Header().Set("Allow", "GET, PUT")
			w.WriteHeader(405)
		}
	}
}

func shelfPreferences(accounts *access.Accounts) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := requestUser(accounts, r)
		if err != nil {
			http.Error(w, "请登录", http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case http.MethodGet:
			preferences, err := accounts.ShelfPreferences(user.ID)
			if err != nil {
				obs.Fail(w, err, "无法加载书架排序偏好", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			encodeJSON(w, preferences)
		case http.MethodPut:
			var preferences access.ShelfPreferences
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
			if err := decoder.Decode(&preferences); err != nil || decoder.Decode(new(any)) != io.EOF ||
				!stableSeriesSorts[preferences.SeriesSort] || !stableVolumeSorts[preferences.VolumeSort] {
				http.Error(w, "无效书架排序", http.StatusBadRequest)
				return
			}
			if err := accounts.SetShelfPreferences(user.ID, preferences); err != nil {
				obs.Fail(w, err, "无法保存书架排序偏好", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "GET, PUT")
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}
}
