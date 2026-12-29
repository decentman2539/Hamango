package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
)

// Trigger an action after authentication but before the upload completes.
type duringUpload func()

func (f duringUpload) Read([]byte) (int, error) { f(); return 0, io.EOF }

func TestImageSearchAPI(t *testing.T) {
	dir := t.TempDir()
	book, err := os.ReadFile("../reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "private-book.cbz"), book, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := catalog.OpenDatabase(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := catalog.Load(dir, db)
	if err != nil {
		t.Fatal(err)
	}
	a, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Create("admin@example.test", "test-password", true); err != nil {
		t.Fatal(err)
	}
	admin, err := a.Login("admin@example.test", "test-password")
	if err != nil {
		t.Fatal(err)
	}
	uid, err := a.CreateWithID("reader@example.test", "test-password", false)
	if err != nil {
		t.Fatal(err)
	}
	key, err := a.CreateKey(uid, "reader")
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	app := obs.HTTP(Handler(lib, nil, a, nil, nil, nil, nil, nil))
	request := func(suffix, credentials, mime string, data []byte, want int) []byte {
		t.Helper()
		method := "POST"
		if suffix == "/status" {
			method = "GET"
		}
		r := httptest.NewRequest(method, "/api/image-search"+suffix, bytes.NewReader(data))
		switch credentials {
		case "admin", "cross-site":
			r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: admin})
			if credentials == "cross-site" {
				r.Header.Set("Sec-Fetch-Site", "cross-site")
			}
		case "reader":
			r.Header.Set("X-API-Key", key.Secret)
		}
		r.Header.Set("Content-Type", mime)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s %s as %s: got %d, want %d (cache %q)", method, suffix, credentials, w.Code, want, w.Header().Get("Cache-Control"))
		}
		return w.Body.Bytes()
	}
	for _, suffix := range []string{"", "/index", "/status"} {
		request(suffix, "", "", nil, 401)
	}
	request("/index", "reader", "", nil, 403)
	request("/index", "cross-site", "", nil, 403)
	request("/index", "admin", "", nil, 503)
	request("/index", "admin", "application/json", []byte("{}"), 400)
	request("", "reader", "text/plain", []byte("private-query"), 415)
	request("", "reader", "image/png", []byte("private-query"), 400)
	request("", "reader", "image/png", make([]byte, (12<<20)+1), 413)
	var pic bytes.Buffer
	img := image.NewGray(image.Rect(0, 0, 240, 320))
	if err := png.Encode(&pic, img); err != nil {
		t.Fatal(err)
	}
	data := append(pic.Bytes(), []byte("private-query")...)
	request("", "reader", "image/jpeg", data, 415)
	request("", "reader", "image/png", data[:33], 400)
	oversize := bytes.Clone(data)
	// A valid IHDR with an excessive pixel count must fail before decompression.
	binary.BigEndian.PutUint32(oversize[16:], 5000)
	binary.BigEndian.PutUint32(oversize[20:], 5000)
	binary.BigEndian.PutUint32(oversize[29:], crc32.ChecksumIEEE(oversize[12:29]))
	request("", "reader", "image/png", oversize, 413)
	check := func(body []byte, total int, enabled, search bool) {
		t.Helper()
		var state struct {
			Total     int
			Enabled   bool
			Libraries []string
			Matches   []json.RawMessage
		}
		if err := json.Unmarshal(body, &state); err != nil || state.Total != total || state.Enabled != enabled ||
			state.Libraries == nil || !enabled && len(state.Libraries) != 0 || enabled && (len(state.Libraries) != 1 || state.Libraries[0] != "我的书库") ||
			(state.Matches != nil) != search || len(state.Matches) != 0 {
			t.Fatalf("unexpected status or matches: %s", body)
		}
	}
	check(request("/status", "reader", "", nil, 200), 0, false, false)
	func() {
		defer obs.Start(&logs, "debug")()
		check(request("", "reader", "image/png", data, 200), 0, false, true)
	}()
	if strings.Contains(logs.String(), "private-") || strings.Contains(logs.String(), key.Secret) {
		t.Fatal("image search leaked private data")
	}
	var trace map[string]any
	if err := json.NewDecoder(&logs).Decode(&trace); err != nil || trace["route"] != "POST /api/image-search" ||
		trace["items"] != float64(0) || trace["query_ms"] == nil || trace["decode_ms"] == nil {
		t.Fatal("missing search metrics", err)
	}
	pic.Reset()
	if err := jpeg.Encode(&pic, img, nil); err != nil {
		t.Fatal(err)
	}
	request("", "admin", "image/jpeg", pic.Bytes(), 200)
	webp, err := base64.StdEncoding.DecodeString("UklGRl4AAABXRUJQVlA4WAoAAAAQAAAADwAABwAAQUxQSAoAAAABB1DAiAhERP8DVlA4IC4AAACQAQCdASoQAAgAAUAmJaACdLoAA5gA/vrv7/+jjf/Rxv/o43/pcH8bss4bpAAA")
	if err != nil {
		t.Fatal(err)
	}
	request("", "reader", "image/webp", webp, 200)
	webp[24]++ // The extended canvas must agree with the embedded frame.
	request("", "reader", "image/webp", webp, 400)
	upload := func(action func(context.CancelFunc)) *httptest.ResponseRecorder {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		body := io.MultiReader(duringUpload(func() { action(cancel) }), bytes.NewReader(pic.Bytes()))
		r := httptest.NewRequest("POST", "/api/image-search", body)
		r.Header.Set("X-API-Key", key.Secret)
		r.Header.Set("Content-Type", "image/jpeg")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r.WithContext(ctx))
		return w
	}
	revoked := upload(func(_ context.CancelFunc) {
		canceled := upload(func(cancel context.CancelFunc) {
			request("", "reader", "image/jpeg", pic.Bytes(), 429)
			cancel()
		})
		if canceled.Body.Len() != 0 {
			t.Fatal("canceled query wrote a response")
		}
		if err := a.SetLibraryPermissions(uid, map[string]bool{primaryLibrary(t, lib): false}); err != nil {
			t.Fatal(err)
		}
	})
	if revoked.Code != 403 {
		t.Fatalf("permission changed during upload: %d", revoked.Code)
	}
	check(request("/status", "reader", "", nil, 200), 0, false, false)
	check(request("", "reader", "image/jpeg", pic.Bytes(), 200), 0, false, true)
	lib.ConfigureImageSearch(t.TempDir(), nil)
	request("/index", "admin", "", nil, 503)
	change := func(token string, enabled bool, want int) {
		t.Helper()
		body, _ := json.Marshal(map[string]bool{"imageSearch": enabled})
		r := httptest.NewRequest("PATCH", "/api/libraries/"+primaryLibrary(t, lib), bytes.NewReader(body))
		if token == admin {
			r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
		} else {
			r.Header.Set("X-API-Key", token)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		var s catalog.Source
		if w.Code != want || want == 200 && (json.Unmarshal(w.Body.Bytes(), &s) != nil || s.ImageSearch != enabled) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	change(key.Secret, true, 403)
	change(admin, true, 200)
	check(request("/index", "admin", "", nil, 200), 1, true, false)
	check(request("", "admin", "image/jpeg", pic.Bytes(), 200), 1, true, true)
	check(request("/status", "reader", "", nil, 200), 0, false, false)
	change(admin, false, 200)
	check(request("/status", "admin", "", nil, 200), 0, false, false)
}
