package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"mangagopher/internal/access"
	obs "mangagopher/internal/observability"
	"mangagopher/internal/reader"
)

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
