package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	obs "hamango/internal/observability"
	"hamango/internal/update"
)

func registerUpdate(mux routes) {
	service := update.New()
	handle := func(w http.ResponseWriter, r *http.Request) {
		user := currentUser(r)
		if !user.Admin || user.KeyID != 0 {
			http.Error(w, "需要管理员登录会话", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost {
			var input struct {
				Version string `json:"version"`
			}
			kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128))
			dec.DisallowUnknownFields()
			if kind != "application/json" || dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || !update.ValidVersion(input.Version) {
				http.Error(w, "请确认要更新的正式版本", 400)
				return
			}
			err := service.Start(r.Context(), input.Version)
			switch {
			case errors.Is(err, update.ErrDisabled):
				http.Error(w, "服务器未启用在线更新", 409)
			case errors.Is(err, update.ErrConflict):
				http.Error(w, "版本已变化或正在更新，请重新检查", 409)
			case err != nil:
				obs.Fail(w, err, "暂时无法确认更新是否受理，请重新检查", 502)
			default:
				w.WriteHeader(http.StatusAccepted)
			}
			return
		}
		q := r.URL.Query()
		if q.Has("progress") {
			if len(q["progress"]) != 1 || q.Get("progress") != "1" || q.Has("refresh") {
				http.Error(w, "无效的检查选项", 400)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			encodeJSON(w, service.Progress())
			return
		}
		if q.Has("refresh") && (len(q["refresh"]) != 1 || q.Get("refresh") != "1") {
			http.Error(w, "无效的检查选项", 400)
			return
		}
		status, err := service.Check(r.Context(), q.Has("refresh"))
		if err != nil {
			obs.Fail(w, err, "暂时无法检查更新", 502)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, status)
	}
	mux.HandleFunc("GET /api/admin/update", handle)
	mux.HandleFunc("POST /api/admin/update", handle)
}
