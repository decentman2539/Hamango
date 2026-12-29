package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
)

func registerImageCache(mux routes, lib *catalog.Library, covers *reader.Covers) {
	for _, method := range []string{"GET", "PUT"} {
		mux.HandleFunc(method+" /api/admin/concurrency", func(w http.ResponseWriter, r *http.Request) {
			if !currentUser(r).Admin {
				http.Error(w, "需要管理员权限", 403)
				return
			}
			// A rejected representation must not persist new limits.
			useGzip, ok := negotiateJSON(w, r, false)
			if !ok {
				return
			}
			if r.Method == http.MethodPut {
				start := time.Now()
				var l struct {
					reader.Limits
					Automatic bool `json:"automatic"`
				}
				dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
				dec.DisallowUnknownFields()
				if dec.Decode(&l) != nil || dec.Decode(new(any)) != io.EOF {
					http.Error(w, "请提供四项并发数", 400)
					return
				}
				if err := covers.SetLimits(r.Context(), l.Limits, l.Automatic); err != nil {
					if errors.Is(err, reader.ErrLimits) {
						http.Error(w, err.Error(), 400)
						return
					}
					obs.Fail(w, err, "无法保存并发设置", 500)
					return
				}
				obs.Event(r.Context(), "library.concurrency", start, nil, slog.Bool("automatic", l.Automatic), slog.Int("scan", l.Scan), slog.Int("background", l.Background), slog.Int("transcodes", l.Transcodes), slog.Int("previews", l.Previews))
			}
			writeNegotiatedJSON(w, r, covers.Concurrency(), useGzip)
		})
	}
	mux.HandleFunc("GET /api/admin/image-cache", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", http.StatusForbidden)
			return
		}
		stats, err := covers.CacheStats(r.Context())
		if err != nil {
			obs.Fail(w, err, "无法读取缓存统计", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, struct {
			reader.CacheStats
			PreviewWarm catalog.PreviewWarmStatus `json:"previewWarm"`
		}{stats, lib.PreviewWarmStatus()})
	})
	// withAccounts restricts all cache mutations to administrators.
	mux.HandleFunc("PUT /api/admin/image-cache", func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		limit, ok := previewLimitRequest(http.MaxBytesReader(w, r.Body, 256))
		if !ok || r.URL.RawQuery != "" {
			http.Error(w, "请只提供整数 limitMiB", http.StatusBadRequest)
			return
		}
		fields := []slog.Attr{slog.String("action", "limit"), slog.String("kind", "previews"), slog.String("library_id", ""), slog.Int64("limit_mib", limit)}
		obs.Note(r.Context(), fields...)
		err := covers.SetPreviewLimit(r.Context(), limit)
		switch {
		case errors.Is(err, reader.ErrPreviewLimit):
			http.Error(w, reader.ErrPreviewLimit.Error(), http.StatusBadRequest)
		case err != nil:
			obs.Fail(w, err, "无法保存内页缩略图缓存上限", http.StatusInternalServerError)
		default:
			obs.Event(r.Context(), "cache.admin", start, nil, fields...)
			w.WriteHeader(http.StatusNoContent)
		}
	})
	for _, action := range []string{"clear", "warm"} {
		mux.HandleFunc("POST /api/admin/image-cache/"+action, func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			kind, library, ok := cacheRequest(http.MaxBytesReader(w, r.Body, 256), action)
			if !ok || r.URL.RawQuery != "" {
				http.Error(w, "无效的缓存类型或书库", http.StatusBadRequest)
				return
			}
			// Warm jobs validate the library when enqueuing.
			if action == "clear" && library != "" {
				allowed, err := visibleLibraries(lib, r, library)
				if err != nil {
					obs.Fail(w, err, "无法读取书库", http.StatusInternalServerError)
					return
				}
				if len(allowed) == 0 {
					http.NotFound(w, r)
					return
				}
			}
			fields := []slog.Attr{slog.String("action", action), slog.String("kind", kind), slog.String("library_id", library)}
			obs.Note(r.Context(), fields...)
			var err error
			if action == "clear" {
				err = covers.ClearCache(r.Context(), kind, library)
			} else if kind == "previews" {
				err = lib.QueuePreviewWarm(library)
			} else {
				err = lib.QueueCoverWarm(library)
			}
			switch {
			case errors.Is(err, sql.ErrNoRows):
				http.NotFound(w, r)
			case errors.Is(err, catalog.ErrPreviewWarmUnavailable):
				http.Error(w, "以图搜漫未启用或已有内页补齐任务在运行", http.StatusConflict)
			case err != nil:
				obs.Fail(w, err, "无法维护图片缓存", http.StatusInternalServerError)
			default:
				obs.Event(r.Context(), "cache.admin", start, nil, fields...)
				w.WriteHeader(http.StatusNoContent)
			}
		})
	}
}

// Zero explicitly removes the limit. A missing, null or duplicated field
// must never be interpreted as a request for unlimited storage.
func previewLimitRequest(body io.Reader) (int64, bool) {
	d := json.NewDecoder(body)
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return 0, false
	}
	var limit *int64
	if key, err := d.Token(); err != nil || key != "limitMiB" || d.Decode(&limit) != nil || limit == nil {
		return 0, false
	}
	end, err := d.Token()
	return *limit, err == nil && end == json.Delim('}') && d.Decode(new(any)) == io.EOF
}

// Only an omitted library means all libraries. Reject duplicate keys, typos,
// empty values and trailing content before passing a scope to a mutation.
func cacheRequest(body io.Reader, action string) (kind, library string, ok bool) {
	d := json.NewDecoder(body)
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return "", "", false
	}
	for d.More() {
		key, err := d.Token()
		var value string
		if err != nil || d.Decode(&value) != nil || value == "" {
			return "", "", false
		}
		switch key {
		case "library":
			if library != "" || !catalog.ValidLibraryID(value) {
				return "", "", false
			}
			library = value
		case "kind":
			if kind != "" || action == "warm" && value != "previews" {
				return "", "", false
			}
			switch value {
			case "covers", "previews", "reading", "all":
				kind = value
			default:
				return "", "", false
			}
		default:
			return "", "", false
		}
	}
	end, err := d.Token()
	return kind, library, err == nil && end == json.Delim('}') && d.Decode(new(any)) == io.EOF && (kind != "" || action == "warm")
}
