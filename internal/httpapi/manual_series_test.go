package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
	"hamango/internal/reader"
)

func TestManualSeriesVisibilityAndIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := catalog.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tags, err := catalog.OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer tags.Close()
	if _, err = reader.New(db); err != nil {
		t.Fatal(err)
	}
	root, other := t.TempDir(), t.TempDir()
	sample, err := os.ReadFile("../archive/testdata/colors.pdf")
	if err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"Alpha.pdf": root, "Beta.pdf": root, "Hidden.pdf": other} {
		if err = os.WriteFile(filepath.Join(dir, name), sample, 0600); err != nil {
			t.Fatal(err)
		}
	}
	lib, err := catalog.Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lib.AddLibrary("Hidden", other, true); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, book := range lib.List() {
		ids[book.Source] = book.ID
	}
	a, b, h := ids["Alpha.pdf"], ids["Beta.pdf"], ids["Hidden.pdf"]
	if a == "" || b == "" || h == "" {
		t.Fatal(ids)
	}
	start := func() *http.ServeMux {
		collections, err := catalog.NewCollections(db)
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		registerShelf(mux, lib, tags, nil)
		registerManualSeries(mux, collections, lib, tags)
		return mux
	}
	mux := start()
	request := func(method, url string, body any, admin bool, want int) []byte {
		t.Helper()
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(method, url, bytes.NewReader(raw))
		u := access.User{ID: 1, Admin: admin, Permissions: map[string]bool{primaryLibrary(t, lib): true}}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), scopeKey{}, u)))
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, url, w.Code, w.Body)
		}
		if !admin && strings.Contains(w.Body.String(), h) {
			t.Fatal("hidden book leaked")
		}
		return w.Body.Bytes()
	}
	for id, label := range map[string]string{a: "星空", b: "旅行", h: "隐藏"} {
		if err := tags.Replace(id, []string{label}); err != nil {
			t.Fatal(err)
		}
	}
	const url = "/api/manual-series"
	save := map[string]any{"name": "Travel", "books": []string{h, a, b}}
	request("POST", url, map[string]any{"name": "bad", "books": []string{a, a}}, true, 400)
	request("POST", url, map[string]any{"name": "bad", "books": []string{a, "missing"}}, true, 400)
	var created struct{ ID string }
	if json.Unmarshal(request("POST", url, save, true, 200), &created) != nil || !strings.HasPrefix(created.ID, "m") {
		t.Fatal(created)
	}
	detail := url + "/" + created.ID
	last := request("GET", detail+"?pageSize=1&page=2", nil, false, 200)
	if !bytes.Contains(last, []byte(b)) || bytes.Contains(last, []byte(a)) || bytes.Contains(last, []byte(h)) {
		t.Fatal("pagination should follow permission filtering", string(last))
	}
	for range 2 {
		result := request("GET", url+"?q=RAV&tag=星空&tag=旅行&excludeTag=隐藏", nil, false, 200)
		if !bytes.Contains(result, []byte(`"count":2`)) || !bytes.Contains(result, []byte(a)) {
			t.Fatal(string(result))
		}
		if resp := request("GET", url+"?tag=隐藏", nil, false, 200); !bytes.Contains(resp, []byte(`"total":0`)) {
			t.Fatal(string(resp))
		}
		payload := request("GET", detail, nil, false, 200)
		if !bytes.Contains(payload, []byte(`"tags":["旅行","星空"]`)) {
			t.Fatal(string(payload))
		}
		if !bytes.Contains(payload, []byte(`"total":2`)) || bytes.Contains(payload, []byte(`"books"`)) {
			t.Fatal(string(payload))
		}
		var rec []map[string]any
		if err = json.Unmarshal(request("GET", "/api/books/"+a+"/recommendations?limit=1", nil, false, 200), &rec); err != nil || len(rec) != 1 || rec[0]["id"] != b || rec[0]["collectionId"] != created.ID {
			t.Fatal(rec, err)
		}
		tags.SetManualSeries(nil)
		mux = start()
	}
	save["id"], save["revision"], save["books"] = created.ID, 1, []string{a, h}
	request("POST", url, save, true, 200)
	request("POST", url, save, true, 409)
	request("DELETE", detail+"?revision=1", nil, true, 409)
	request("DELETE", detail+"?revision=2", nil, true, 204)
	request("GET", detail, nil, true, 404)
	if rec := request("GET", "/api/books/"+a+"/recommendations", nil, true, 200); bytes.Contains(rec, []byte(created.ID)) {
		t.Fatal(string(rec))
	}
}
