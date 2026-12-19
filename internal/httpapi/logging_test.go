package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	obs "hamango/internal/observability"
)

func TestPreviewDiagnostics(t *testing.T) {
	data, err := os.ReadFile("../reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	db, app, prefix, secret := pageFixture(t, data)
	var out bytes.Buffer
	stop := obs.Start(&out, "debug")
	h := obs.HTTP(app)
	var ids []string
	for i := 0; i < 3; i++ {
		if i == 2 {
			if _, err := testImageCache(t, db).Exec("DROP TABLE page_previews"); err != nil {
				stop()
				t.Fatal(err)
			}
		}
		r := httptest.NewRequest("GET", prefix+"/pages/1?thumbnail=1&q=private", nil)
		r.Header.Set("X-API-Key", secret)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		ids = append(ids, w.Header().Get("X-Request-ID"))
		if w.Code != 200 {
			stop()
			t.Fatal(w.Code)
		}
	}
	stop()
	log := out.String()
	if strings.Contains(log, secret) || strings.Contains(log, "private") || strings.Contains(log, "book.cbz") {
		t.Fatal("leaked private data")
	}
	var n, codecs, failures int
	for _, line := range strings.Split(strings.TrimSpace(log), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatal(err)
		}
		switch m["msg"] {
		case "image.codec":
			if (m["request_id"] != ids[0] && m["request_id"] != ids[2]) || m["format"] != "jpeg" || m["output_bytes"].(float64) <= 0 {
				t.Fatal(line)
			}
			codecs++
		case "cache.preview_read":
			if m["request_id"] != ids[2] || m["stack"] == nil || !strings.Contains(m["error"].(string), "sqlite") {
				t.Fatal(line)
			}
			failures++
		case "http.request":
			if m["route"] != "GET /api/books/{id}/pages/{page}" || m["request_id"] != ids[n] || m["page"] != float64(1) ||
				m["variant"] != "thumbnail" || m["output_type"] != "image/jpeg" {
				t.Fatal(line)
			}
			if n == 0 && m["cache"] != "miss" || n == 1 && m["cache"] != "hit" {
				t.Fatal(line)
			}
			for _, key := range []string{"file_check_ms", "preview_read_ms", "preview_write_ms", "queue_ms", "codec_ms", "decode_us", "encode_us"} {
				if n == 1 && key != "file_check_ms" && key != "preview_read_ms" {
					if m[key] != nil {
						t.Errorf("cache hit recorded %s: %s", key, line)
					}
				} else if d, ok := m[key].(float64); !ok || d < 0 {
					t.Errorf("invalid %s on request %d: %v", key, n, m[key])
				}
			}
			n++
		}
	}
	if n != 3 || codecs != 2 || failures == 0 {
		t.Fatal(log)
	}
}

func TestBrowserDiagnostic(t *testing.T) {
	data, err := os.ReadFile("../reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	_, app, prefix, secret := pageFixture(t, data)
	var out bytes.Buffer
	stop := obs.Start(&out, "info")
	h := obs.HTTP(app)
	request := func(method, url, body, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.Header.Set("X-API-Key", key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := request("GET", prefix+"/pages/1", "", secret)
	id := w.Header().Get("X-Request-ID")
	if id == "" || !strings.Contains(w.Header().Get("Server-Timing"), id) {
		stop()
		t.Fatal("missing page timing")
	}
	sample := `{"kind":"page","requestId":"` + id + `","wait":200,"transfer":1400,"ready":1650}`
	for _, tc := range []struct {
		body, key string
		code      int
	}{
		{sample, "", 401}, {sample, secret, 204}, {strings.Replace(sample, id, "private", 1), secret, 400},
		{strings.Replace(sample, "1400", "-5", 1), secret, 400}, {sample + "{}", secret, 400},
		{strings.Repeat(" ", 1024) + sample, secret, 400},
	} {
		got := request("POST", "/api/me/diagnostics", tc.body, tc.key)
		if got.Code != tc.code {
			stop()
			t.Fatal(got.Code, tc.code)
		}
	}
	stop()
	if strings.Count(out.String(), `"msg":"browser.load"`) != 1 || !strings.Contains(out.String(), `"source_request_id":"`+id+`"`) || strings.Contains(out.String(), "private") {
		t.Fatal(out.String())
	}
}
