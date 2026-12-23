package httpapi

import (
	"bytes"
	"errors"
	"image/jpeg"
	"io"
	"net/http"

	"hamango/internal/access"
	obs "hamango/internal/observability"
)

func accountAvatar(accounts *access.Accounts) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, err := accounts.Resolve(sessionToken(r))
		if err != nil {
			http.Error(w, "请登录", 401)
			return
		}
		var avatar []byte
		if r.Method == "PUT" {
			data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "头像不能超过 64 KiB", 413)
				return
			}
			if err != nil || r.Header.Get("Content-Type") != "image/jpeg" {
				http.Error(w, "请上传 JPEG 头像", 400)
				return
			}
			config, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if err != nil || config.Width != config.Height || config.Width < 1 || config.Width > 128 {
				http.Error(w, "头像需为不超过 128 × 128 的正方形 JPEG", 400)
				return
			}
			img, err := jpeg.Decode(bytes.NewReader(data))
			if err != nil {
				http.Error(w, "头像无法解码", 400)
				return
			}
			var out bytes.Buffer
			if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 88}); err != nil {
				obs.Fail(w, err, "无法处理头像", 500)
				return
			}
			avatar = out.Bytes()
		}
		if err := accounts.SetAvatar(u.ID, avatar); err != nil {
			obs.Fail(w, err, "无法保存头像", 500)
			return
		}
		if avatar == nil {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, map[string][]byte{"avatar": avatar})
	}
}
