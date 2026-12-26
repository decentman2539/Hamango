package httpapi

import (
	"bytes"
	"errors"
	"image"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"strings"
	"time"

	"hamango/internal/access"
	"hamango/internal/archive"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/visual"
)

const imageSearchPath = "/api/image-search"

func registerImageSearch(mux routes, lib *catalog.Library, accounts *access.Accounts) {
	status := func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		state := lib.ImageSearchStatus(currentUser(r).CanRead)
		obs.Note(r.Context(), obs.Elapsed("query_ms", start))
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, state)
	}
	mux.HandleFunc("GET "+imageSearchPath+"/status", status)
	// Only the exact search POST is read-only. withAccounts restricts this
	// separate route to admins. An empty request also excludes HTML forms.
	mux.HandleFunc("POST "+imageSearchPath+"/index", func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 0)); err != nil || r.Header.Get("Content-Type") != "" || r.URL.RawQuery != "" {
			http.Error(w, "启用索引无需请求体或参数", 400)
			return
		}
		start := time.Now()
		err := lib.EnableImageSearch(r.Context())
		obs.Note(r.Context(), obs.Elapsed("save_ms", start))
		if err != nil {
			imageSearchError(w, r, err)
			return
		}
		status(w, r)
	})

	// Limit both the memory held by uploads and concurrent index reads.
	slots := make(chan struct{}, 2)
	mux.HandleFunc("POST "+imageSearchPath, func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "正在处理其他图片，请稍后重试", 429)
			return
		}
		ctx := r.Context()
		img := searchPicture(w, r)
		if img == nil || ctx.Err() != nil {
			return
		}
		user := currentUser(r)
		start := time.Now()
		result, err := lib.SearchImage(ctx, img, user.CanRead)
		obs.Note(ctx, obs.Elapsed("query_ms", start), slog.Int("items", len(result.Matches)))
		if err != nil {
			imageSearchError(w, r, err)
			return
		}
		// A large upload and disk scan can outlive a login or a permission
		// change. Counts and hits must both use the same, still valid scope.
		current, err := requestUser(accounts, r)
		if err != nil || current.ID != user.ID {
			http.Error(w, "请重新登录", 401)
			return
		}
		if current.Admin != user.Admin || !maps.Equal(current.Permissions, user.Permissions) {
			http.Error(w, "书库权限已变化，请重新搜索", 403)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, result)
	})
}

func imageSearchError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	if errors.Is(err, catalog.ErrImageSearchUnavailable) {
		obs.Fail(w, err, "图片搜索索引暂不可用", 503)
		return
	}
	obs.Fail(w, err, "无法处理图片搜索", 500)
}

func searchPicture(w http.ResponseWriter, r *http.Request) image.Image {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || (kind != "image/png" && kind != "image/jpeg" && kind != "image/webp") {
		http.Error(w, "请上传 PNG、JPEG 或 WebP 图片", 415)
		return nil
	}
	start := time.Now()
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 12<<20))
	obs.Note(r.Context(), obs.Elapsed("upload_ms", start))
	if r.Context().Err() != nil {
		return nil
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "图片不能超过 12 MiB，请裁剪后重试", 413)
		return nil
	}
	actual := http.DetectContentType(data)
	if err != nil || !strings.HasPrefix(actual, "image/") {
		http.Error(w, "无法读取图片", 400)
		return nil
	}
	if actual != kind {
		http.Error(w, "图片格式与 Content-Type 不符", 415)
		return nil
	}
	start = time.Now()
	defer func() { obs.Note(r.Context(), obs.Elapsed("decode_ms", start)) }()
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		http.Error(w, "无法读取图片尺寸", 400)
		return nil
	}
	side := max(cfg.Width, cfg.Height)
	if side > 32768 || cfg.Width > 24_000_000/cfg.Height {
		http.Error(w, "图片不能超过 2400 万像素或单边 32768 像素，请裁剪后重试", 413)
		return nil
	}
	width, height := cfg.Width, cfg.Height
	if side > visual.QuerySide {
		width, height = max(1, width*visual.QuerySide/side), max(1, height*visual.QuerySide/side)
	}
	opts := archive.DecodeOptions{Context: r.Context(), Size: uint64(len(data))}
	var img image.Image
	if format == "webp" {
		img, err = archive.DecodeWebP(bytes.NewReader(data), width, height, opts)
	} else {
		img, err = archive.DecodeThumbnail(bytes.NewReader(data), format, cfg, width, height, opts)
	}
	if err != nil && r.Context().Err() == nil {
		http.Error(w, "图片无法解码", 400)
		return nil
	}
	return img
}
