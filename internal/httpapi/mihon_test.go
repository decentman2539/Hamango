package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
	"hamango/internal/reader"
)

func TestMihonPageListRespectsLibraryAccess(t *testing.T) {
	root := t.TempDir()
	data, err := os.ReadFile("../archive/testdata/colors.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "comic.pdf"), data, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := catalog.OpenDatabase(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := catalog.Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	book := lib.List()[0]
	mux := http.NewServeMux()
	registerMihonPages(mux, lib, func(http.ResponseWriter, *http.Request) {})
	for _, admin := range []bool{false, true} {
		req := httptest.NewRequest("GET", "/api/v1/books/"+book.ID+"/pages", nil)
		user := access.User{Admin: admin}
		if !admin {
			user.Permissions = map[string]bool{book.LibraryID: false}
		}
		req = req.WithContext(context.WithValue(req.Context(), scopeKey{}, user))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if !admin {
			if w.Code != 404 {
				t.Fatalf("restricted status: %d", w.Code)
			}
			continue
		}
		var pages []struct {
			Number    int
			MediaType string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &pages); w.Code != 200 || err != nil || len(pages) != book.Pages || pages[0].Number != 1 || pages[0].MediaType != "image/jpeg" {
			t.Fatalf("page list: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestMihonPNGPageHasSeparateCacheValidator(t *testing.T) {
	root := t.TempDir()
	var content bytes.Buffer
	comic := zip.NewWriter(&content)
	page, err := comic.Create("1.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(page, image.NewRGBA(image.Rect(0, 0, 4, 6)), nil); err != nil {
		t.Fatal(err)
	}
	if err := comic.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Comic.cbz"), content.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := catalog.OpenDatabase(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := catalog.Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.Create("reader@example.test", "reader-password", true); err != nil {
		t.Fatal(err)
	}
	key, err := accounts.CreateKey(1, "Mihon")
	if err != nil {
		t.Fatal(err)
	}
	covers, err := reader.NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer covers.Close()
	handler := Handler(lib, nil, accounts, nil, nil, nil, nil, covers)
	endpoint := "/api/v1/books/" + lib.List()[0].ID + "/pages/1"
	request := func(query, etag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", endpoint+query, nil)
		req.Header.Set("X-API-Key", key.Secret)
		req.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	original := request("", "")
	if original.Code != 200 || original.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("original: %d %v", original.Code, original.Header())
	}
	originalETag := original.Header().Get("ETag")
	converted := request("?convert=png", originalETag)
	if converted.Code != 200 || converted.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("converted: %d %v", converted.Code, converted.Header())
	}
	bitmap, err := png.Decode(converted.Body)
	if err != nil || bitmap.Bounds().Size() != image.Pt(4, 6) {
		t.Fatalf("invalid PNG: %v", err)
	}
	pngETag := converted.Header().Get("ETag")
	if pngETag == "" || pngETag == originalETag {
		t.Fatalf("PNG ETag: %q", pngETag)
	}
	if cached := request("?convert=png", pngETag); cached.Code != 304 {
		t.Fatalf("cache status: %d", cached.Code)
	}
}

func TestMihonSeriesSearchForReader(t *testing.T) {
	root, hidden := t.TempDir(), t.TempDir()
	path := filepath.Join(t.TempDir(), "test.db")
	store, err := catalog.OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	db, err := catalog.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	data, err := os.ReadFile("../archive/testdata/colors.pdf")
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{root, hidden} {
		if err := os.Mkdir(filepath.Join(folder, "Atlas"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "Atlas", "1.pdf"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	lib, err := catalog.Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	primary := primaryLibrary(t, lib)
	hiddenSource, err := lib.AddLibrary("Hidden", hidden, true)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.Create("reader@example.test", "reader-password", false); err != nil {
		t.Fatal(err)
	}
	key, err := accounts.CreateKey(1, "Mihon")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/v1/series/list?page=0", bytes.NewBufferString(`{"fullTextSearch":"Atlas","condition":{"allOf":[{"deleted":{"operator":"isFalse"}}]}}`))
	req.Header.Set("X-API-Key", key.Secret)
	w := httptest.NewRecorder()
	covers, err := reader.NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer covers.Close()
	lists, err := catalog.NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	shelf, err := store.Shelf(context.Background(), catalog.ShelfFilter{Libraries: []string{primary, hiddenSource.ID}, Limit: 2})
	if err != nil || len(shelf.Items) != 2 {
		t.Fatalf("fixture: %+v %v", shelf, err)
	}
	if shelf.Items[0].LibraryID != primary {
		slices.Reverse(shelf.Items)
	}
	list := catalog.ReadList{Public: true, Name: "Weekend", Books: []string{shelf.Items[1].ID, shelf.Items[0].ID}}
	if err := lists.Save(&list); err != nil {
		t.Fatal(err)
	}
	collections, err := catalog.NewCollections(db)
	if err != nil {
		t.Fatal(err)
	}
	collection := catalog.Collection{Name: "Atlas Picks", Series: []catalog.SeriesRef{{LibraryID: hiddenSource.ID, Series: "Atlas"}, {LibraryID: primary, Series: "Atlas"}}}
	if err := collections.Save(&collection); err != nil {
		t.Fatal(err)
	}
	progress, err := reader.New(db)
	if err != nil {
		t.Fatal(err)
	}
	handler := Handler(lib, store, accounts, progress, lists, collections, nil, covers)
	if err := store.Replace(shelf.Items[0].ID, []string{"visible-tag"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Replace(shelf.Items[1].ID, []string{"hidden-tag"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSeriesMetadata(catalog.SeriesRef{LibraryID: primary, Series: "Atlas"}, catalog.SeriesMetadata{Publisher: "Visible Press", Genres: []string{"Fantasy"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSeriesMetadata(catalog.SeriesRef{LibraryID: hiddenSource.ID, Series: "Atlas"}, catalog.SeriesMetadata{Publisher: "Hidden Press", Genres: []string{"Mystery"}}); err != nil {
		t.Fatal(err)
	}

	t.Run("web genre filters", func(t *testing.T) {
		if err := store.EnableShelfRevisions(); err != nil {
			t.Fatal(err)
		}
		login := httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"email":"reader@example.test","password":"reader-password"}`))
		session := httptest.NewRecorder()
		handler.ServeHTTP(session, login)
		cookies := session.Result().Cookies()
		if session.Code != http.StatusNoContent || len(cookies) != 1 {
			t.Fatalf("login status: %d", session.Code)
		}
		for _, sample := range []struct{ path, want string }{
			{"/api/shelf/genres", `["Fantasy"]`},
			{"/api/shelf/genres?library=" + hiddenSource.ID, `[]`},
			{"/api/books?genre=missing&genre=fantasy&tag=visible-tag", `"total":1`},
			{"/api/series?genre=fantasy&tag=missing", `"total":0`},
			{"/api/series?genre=Mystery", `"total":0`},
			{"/api/series?mixed=true", `"seriesTotal":1`},
			{"/api/series?mixed=true&library=" + hiddenSource.ID, `"bookTotal":0`},
		} {
			request := httptest.NewRequest("GET", sample.path, nil)
			request.AddCookie(cookies[0])
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), sample.want) {
				t.Errorf("%s: %d %s", sample.path, response.Code, response.Body.String())
			}
		}
		pageWithValidator := func(path, tag string, status int) string {
			t.Helper()
			request := httptest.NewRequest("GET", path, nil)
			request.AddCookie(cookies[0])
			if tag != "" {
				request.Header.Set("If-None-Match", tag)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			stamp := response.Header().Get("ETag")
			if response.Code != status || stamp == "" || (status == 304 && response.Body.Len() != 0) {
				t.Fatalf("shelf validation: %s status %d, tag %q", path, response.Code, stamp)
			}
			return stamp
		}
		const shelfURL = "/api/books?genre=fantasy"
		ref := catalog.SeriesRef{LibraryID: primary, Series: "Atlas"}
		metadata, err := store.SeriesMetadata(ref)
		if err != nil {
			t.Fatal(err)
		}
		before := pageWithValidator(shelfURL, "", 200)
		pageWithValidator(shelfURL, before, 304)
		pageWithValidator(shelfURL+"&page=2", before, 200)
		pageWithValidator("/api/series?genre=fantasy", before, 200)
		updated := metadata
		updated.Genres = []string{"Adventure"}
		if err := store.SaveSeriesMetadata(ref, updated); err != nil {
			t.Fatal(err)
		}
		if after := pageWithValidator(shelfURL, before, 200); after == before {
			t.Error("genre edit did not invalidate the shelf revision")
		}
		if err := store.SaveSeriesMetadata(ref, metadata); err != nil {
			t.Fatal(err)
		}

	})

	visibleColorist, hiddenColorist := "Ada", "Private Artist"
	for i, name := range []*string{&visibleColorist, &hiddenColorist} {
		if _, err := lib.PatchMetadata(shelf.Items[i].ID, map[string]*string{"colorist": name}); err != nil {
			t.Fatal(err)
		}
	}

	for endpoint, want := range map[string]string{"tags": `["visible-tag"]`, "publishers": `["Visible Press"]`, "genres": `["Fantasy"]`, "authors": `[{"role":"colorist","name":"Ada"},{"role":"writer","name":"Fixture"}]`} {
		request := httptest.NewRequest("GET", "/api/v1/"+endpoint, nil)
		request.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != 200 || strings.TrimSpace(response.Body.String()) != want {
			t.Fatalf("%s: %d %s", endpoint, response.Code, response.Body.String())
		}
	}
	for role, total := range map[string]string{"colorist": `"totalElements":1`, "writer": `"totalElements":0`} {
		request := httptest.NewRequest("POST", mihonSeriesListPath, strings.NewReader(`{"condition":{"allOf":[{"author":{"operator":"is","value":{"name":"ada","role":"`+role+`"}}}]}}`))
		request.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != 200 || !strings.Contains(response.Body.String(), total) {
			t.Errorf("author role %s: %d %s", role, response.Code, response.Body.String())
		}
	}
	for _, item := range shelf.Items {
		if _, err := lib.PatchMetadata(item.ID, map[string]*string{"colorist": nil}); err != nil {
			t.Fatal(err)
		}
	}

	for _, sample := range []struct{ terms, want string }{
		{`{"anyOf":[{"genre":{"operator":"is","value":"missing"}},{"genre":{"operator":"is","value":"fantasy"}}]}`, `"totalElements":1`},
		{`{"genre":{"operator":"is","value":"Mystery"}}`, `"totalElements":0`},
	} {
		req := httptest.NewRequest("POST", mihonSeriesListPath, strings.NewReader(`{"condition":{"allOf":[`+sample.terms+`]}}`))
		req.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != 200 || !strings.Contains(response.Body.String(), sample.want) ||
			(sample.want == `"totalElements":1` && !strings.Contains(response.Body.String(), `"genres":["Fantasy"]`)) {
			t.Fatalf("genre: %d %s", response.Code, response.Body.String())
		}
	}

	for _, endpoint := range []string{mihonSeriesListPath, mihonBooksListPath} {
		request := httptest.NewRequest("POST", endpoint, strings.NewReader(`{"condition":{"allOf":[{"anyOf":[{"tag":{"operator":"is","value":"missing"}},{"tag":{"operator":"is","value":"visible-tag"}}]}]}}`))
		request.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != 200 || !strings.Contains(response.Body.String(), `"totalElements":1`) {
			t.Fatalf("%s: %d %s", endpoint, response.Code, response.Body.String())
		}
	}

	for _, endpoint := range []string{mihonSeriesListPath, mihonBooksListPath} {
		req := httptest.NewRequest("POST", endpoint, strings.NewReader(`{"condition":{"allOf":[{"anyOf":[{"author":{"operator":"is","value":{"name":"Fixture","role":"writer"}}}]}]}}`))
		req.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != 200 || !strings.Contains(response.Body.String(), `"totalElements":1`) {
			t.Fatalf("author: %d %s", response.Code, response.Body.String())
		}
	}

	for publisher, total := range map[string]int{"Visible Press": 1, "Hidden Press": 0} {
		req := httptest.NewRequest("POST", mihonSeriesListPath, strings.NewReader(fmt.Sprintf(`{"condition":{"allOf":[{"anyOf":[{"publisher":{"operator":"is","value":%q}}]}]}}`, publisher)))
		req.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != 200 || !strings.Contains(response.Body.String(), fmt.Sprintf(`"totalElements":%d`, total)) {
			t.Fatalf("publisher: %d %s", response.Code, response.Body.String())
		}
	}

	for _, tc := range []struct{ method, path, body, expected string }{
		{"POST", "/api/v1/series/list?sort=random,asc", `{}`, `"totalElements":1`},
		{"GET", "/api/v1/collections?unpaged=true", "", `"seriesIds":["` + mihonSeriesID(collection.Series[1]) + `"]`},
		{"POST", "/api/v1/series/list?sort=collection.number,asc", fmt.Sprintf(`{"condition":{"allOf":[{"collectionId":{"operator":"is","value":"%d"}}]}}`, collection.ID), `"totalElements":1`},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != 200 || !strings.Contains(response.Body.String(), tc.expected) || strings.Contains(response.Body.String(), mihonSeriesID(collection.Series[0])) {
			t.Fatalf("%s: %d %s", tc.path, response.Code, response.Body.String())
		}
	}

	if err := store.SaveSeriesMetadata(catalog.SeriesRef{LibraryID: primary, Series: "Atlas"}, catalog.SeriesMetadata{Status: "ONGOING", Publisher: "Visible Press", Summary: "Atlas description"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		alternatives string
		total        int
	}{
		{`{"seriesStatus":{"operator":"is","value":"ENDED"}},{"seriesStatus":{"operator":"is","value":"ONGOING"}}`, 1},
		{`{"seriesStatus":{"operator":"is","value":"ENDED"}}`, 0},
	} {
		req := httptest.NewRequest("POST", mihonSeriesListPath, strings.NewReader(`{"condition":{"allOf":[{"anyOf":[`+tc.alternatives+`]}]}}`))
		req.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		var result struct{ TotalElements int }
		if err := json.Unmarshal(response.Body.Bytes(), &result); response.Code != 200 || err != nil || result.TotalElements != tc.total {
			t.Fatalf("series status: %d %s", response.Code, response.Body.String())
		}
	}

	if err := progress.Save(99, shelf.Items[0].ID, 2); err != nil {
		t.Fatal(err)
	}
	for _, sample := range []struct {
		user  int64
		page  int
		state string
	}{{1, 0, "UNREAD"}, {1, 1, "IN_PROGRESS"}, {1, 2, "READ"}} {
		if sample.page > 0 {
			if err := progress.Save(sample.user, shelf.Items[0].ID, sample.page); err != nil {
				t.Fatal(err)
			}
		}
		for _, endpoint := range []string{mihonSeriesListPath, mihonBooksListPath} {
			for _, state := range []string{"UNREAD", "IN_PROGRESS", "READ"} {
				req := httptest.NewRequest("POST", endpoint, strings.NewReader(fmt.Sprintf(`{"condition":{"allOf":[{"anyOf":[{"readStatus":{"operator":"is","value":%q}}]}]}}`, state)))
				req.Header.Set("X-API-Key", key.Secret)
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, req)
				var result struct{ TotalElements int }
				if err := json.Unmarshal(response.Body.Bytes(), &result); response.Code != 200 || err != nil || (result.TotalElements == 1) != (state == sample.state) {
					t.Fatalf("%s page %d state %s: %d %s", endpoint, sample.page, state, response.Code, response.Body.String())
				}
			}
		}
	}

	bookPath := "/api/v1/books/" + shelf.Items[0].ID + "/read-progress"
	for _, tc := range []struct {
		method, path, body string
		status, page       int
	}{
		{"PATCH", bookPath, `{"page":1}`, 204, 1},
		{"PATCH", bookPath, `{"page":3}`, 400, 1},
		{"PATCH", "/api/v1/books/" + shelf.Items[1].ID + "/read-progress", `{"completed":true}`, 404, 1},
		{"PATCH", bookPath, `{"completed":true}`, 204, 2},
		{"DELETE", bookPath, "", 204, 0},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != tc.status {
			t.Fatalf("progress %s: %d %s", tc.method, response.Code, response.Body.String())
		}
		req = httptest.NewRequest("GET", "/api/books/"+shelf.Items[0].ID+"/progress?recorded=true", nil)
		req.Header.Set("X-API-Key", key.Secret)
		response = httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		var page int
		if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || response.Code != 200 || page != tc.page {
			t.Fatalf("web progress: %d %s", response.Code, response.Body.String())
		}
	}

	newer := catalog.ReadList{Public: true, Name: "Alphabetical (first)", Books: []string{shelf.Items[0].ID}}
	if err := lists.Save(&newer); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ sort, first string }{
		{"createdDate,asc", "Weekend"}, {"createdDate,desc", newer.Name},
		{"lastModifiedDate,desc", "Weekend"},
	} {
		if tc.sort == "lastModifiedDate,desc" {
			if err := lists.Settings(list.ID, list.Revision, &list.Name, nil); err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest("GET", "/api/v1/readlists?sort="+tc.sort, nil)
		req.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		var result struct{ Content []mihonReadList }
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || len(result.Content) != 2 || result.Content[0].Name != tc.first || result.Content[0].CreatedDate == "" || result.Content[0].LastModifiedDate == "" {
			t.Fatalf("%s: %d %s", tc.sort, response.Code, response.Body.String())
		}
	}

	for _, tc := range []struct {
		query              string
		count, total, page int
		first              string
	}{
		{"size=1&page=0", 1, 2, 0, newer.Name},
		{"size=1&page=1", 1, 2, 1, "Weekend"},
		{"size=1&page=2", 0, 2, 2, ""},
		{"size=1&page=2&unpaged=true", 2, 2, 0, newer.Name},
		{"size=1&library_id=" + hiddenSource.ID + "&library_id=" + primary, 1, 2, 0, newer.Name},
	} {
		req := httptest.NewRequest("GET", "/api/v1/readlists?"+tc.query, nil)
		req.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		var result struct {
			Content               []mihonReadList
			TotalElements, Number int
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); response.Code != 200 || err != nil || len(result.Content) != tc.count || result.TotalElements != tc.total || result.Number != tc.page {
			t.Fatalf("%s: %d %s", tc.query, response.Code, response.Body.String())
		}
		if tc.count > 0 && result.Content[0].Name != tc.first {
			t.Fatalf("%s: first list %q", tc.query, result.Content[0].Name)
		}
	}

	listPath := fmt.Sprintf("/api/v1/readlists/%d", list.ID)
	for _, tc := range []struct {
		path   string
		status int
		body   string
	}{
		{"/api/v1/readlists?search=week&library_id=" + primary + "&page=0", 200, `"name":"Weekend"`},
		{"/api/v1/readlists?search=week&library_id=" + hiddenSource.ID, 200, `"content":[]`},
		{"/api/v1/readlists?search=%5C%28first%5C%29", 200, `"name":"Alphabetical (first)"`},
		{listPath, 200, `"filtered":true`},
		{listPath + "/books?unpaged=true", 200, `"tags":["visible-tag"]`},
		{listPath + "/thumbnail", 307, ""},
	} {
		req := httptest.NewRequest("GET", tc.path, nil)
		req.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.body) || strings.Contains(response.Body.String(), shelf.Items[1].ID) {
			t.Fatalf("%s: %d %s", tc.path, response.Code, response.Body.String())
		}
	}

	for _, tc := range []struct {
		page, library string
		count, total  int
	}{
		{"0", primary, 1, 1}, {"1", primary, 0, 1}, {"0", hiddenSource.ID, 0, 0},
	} {
		request := httptest.NewRequest("POST", "/api/v1/books/list?page="+tc.page+"&sort=metadata.title,desc", strings.NewReader(fmt.Sprintf(`{"search":"Color Study","condition":{"allOf":[{"deleted":{"operator":"isFalse"}},{"libraryId":{"operator":"is","value":%q}}]}}`, tc.library)))
		request.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		var result struct {
			Content       []mihonBook
			Last          bool
			TotalElements int
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != 200 || len(result.Content) != tc.count || result.TotalElements != tc.total || !result.Last {
			t.Fatalf("book search page %s library %s: %d %s", tc.page, tc.library, response.Code, response.Body.String())
		}
		for _, book := range result.Content {
			detail := httptest.NewRequest("GET", "/api/v1/books/"+book.ID, nil)
			detail.Header.Set("X-API-Key", key.Secret)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, detail)
			var found mihonBook
			if err := json.Unmarshal(response.Body.Bytes(), &found); err != nil || response.Code != 200 || found.ID != book.ID || found.Metadata.NumberSort != book.Metadata.NumberSort || !slices.Equal(book.Metadata.Tags, found.Metadata.Tags) || book.LibraryID != primary || found.LibraryID != primary {
				t.Fatalf("book detail: %d %s", response.Code, response.Body.String())
			}
		}
	}
	librariesRequest := httptest.NewRequest("GET", "/api/v1/libraries", nil)
	librariesRequest.Header.Set("X-API-Key", key.Secret)
	librariesResponse := httptest.NewRecorder()
	handler.ServeHTTP(librariesResponse, librariesRequest)
	var libraries []struct{ ID string }
	if err := json.Unmarshal(librariesResponse.Body.Bytes(), &libraries); err != nil || librariesResponse.Code != 200 || len(libraries) != 1 || libraries[0].ID != primary {
		t.Fatalf("libraries: %d %s", librariesResponse.Code, librariesResponse.Body.String())
	}
	for _, tc := range []struct {
		library string
		total   int
	}{{primary, 1}, {hiddenSource.ID, 0}} {
		filtered := httptest.NewRequest("POST", mihonSeriesListPath, strings.NewReader(fmt.Sprintf(`{"condition":{"allOf":[{"anyOf":[{"libraryId":{"operator":"is","value":%q}}]}]}}`, tc.library)))
		filtered.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, filtered)
		var data struct{ TotalElements int }
		if err := json.Unmarshal(response.Body.Bytes(), &data); err != nil || response.Code != 200 || data.TotalElements != tc.total {
			t.Fatalf("library %s: %d %s", tc.library, response.Code, response.Body.String())
		}
	}
	handler.ServeHTTP(w, req)
	var result struct {
		TotalElements int
		Last          bool
		Content       []struct{ ID, Name string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); w.Code != 200 || err != nil || result.TotalElements != 1 || !result.Last || len(result.Content) != 1 || result.Content[0].Name != "Atlas" {
		t.Fatalf("series: %d %s", w.Code, w.Body.String())
	}
	requireMihonFields(t, w.Body.Bytes(), "empty", "first", "number", "numberOfElements", "size", "totalPages")
	var seriesPage struct{ Content []json.RawMessage }
	if err := json.Unmarshal(w.Body.Bytes(), &seriesPage); err != nil {
		t.Fatal(err)
	}
	requireMihonFields(t, seriesPage.Content[0], "created", "lastModified", "fileLastModified", "metadata", "booksMetadata")

	checkMetadata := func(raw []byte) {
		t.Helper()
		var series struct {
			Metadata      struct{ Status, Publisher, Summary string }
			BooksMetadata struct {
				Authors []mihonAuthor
				Tags    []string
			}
		}
		if err := json.Unmarshal(raw, &series); err != nil || series.Metadata.Status != "ONGOING" || series.Metadata.Publisher != "Visible Press" || series.Metadata.Summary != "Atlas description" || !slices.Equal(series.BooksMetadata.Authors, []mihonAuthor{{Name: "Fixture", Role: "writer"}}) || !slices.Equal(series.BooksMetadata.Tags, []string{"visible-tag"}) {
			t.Fatalf("series metadata: %s", raw)
		}
	}
	checkMetadata(seriesPage.Content[0])

	thumb := httptest.NewRequest("GET", "/api/v1/series/"+result.Content[0].ID+"/thumbnail", nil)
	thumb.Header.Set("X-API-Key", key.Secret)
	cover := httptest.NewRecorder()
	handler.ServeHTTP(cover, thumb)
	if cover.Code != 307 {
		t.Fatalf("series thumbnail: %d", cover.Code)
	}
	for _, suffix := range []string{"", "/books?unpaged=true&media_status=READY&deleted=false"} {
		request := httptest.NewRequest("GET", "/api/v1/series/"+result.Content[0].ID+suffix, nil)
		request.Header.Set("X-API-Key", key.Secret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != 200 {
			t.Fatalf("series%s: %d %s", suffix, response.Code, response.Body.String())
		}
		if suffix == "" {
			checkMetadata(response.Body.Bytes())
		}
		if suffix != "" {
			var books struct {
				Content []struct {
					ID       string
					Media    struct{ PagesCount int }
					Metadata struct{ Tags []string }
				}
			}
			if err := json.Unmarshal(response.Body.Bytes(), &books); err != nil || len(books.Content) != 1 || books.Content[0].Media.PagesCount != 2 || !slices.Equal(books.Content[0].Metadata.Tags, []string{"visible-tag"}) {
				t.Fatalf("books: %s", response.Body.String())
			}
			for _, path := range []string{"", "/pages", "/pages/2", "/thumbnail"} {
				request := httptest.NewRequest("GET", "/api/v1/books/"+books.Content[0].ID+path, nil)
				request.Header.Set("X-API-Key", key.Secret)
				page := httptest.NewRecorder()
				handler.ServeHTTP(page, request)
				if page.Code != 200 {
					t.Fatalf("%s: status %d", path, page.Code)
				}
				if path == "" {
					var detail mihonBook
					if err := json.Unmarshal(page.Body.Bytes(), &detail); err != nil || detail.ID != books.Content[0].ID || detail.SeriesID != result.Content[0].ID || detail.Media.PagesCount != 2 || !slices.Equal(detail.Metadata.Tags, []string{"visible-tag"}) || !slices.Equal(detail.Metadata.Authors, []mihonAuthor{{Name: "Fixture", Role: "writer"}}) {
						t.Fatalf("detail: %+v, %v", detail, err)
					}
				}
				if path == "/pages/2" || path == "/thumbnail" {
					if _, err := jpeg.Decode(page.Body); err != nil {
						t.Fatal(err)
					}
				}
			}

		}
	}
}

func requireMihonFields(t *testing.T, raw []byte, fields ...string) {
	t.Helper()
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	for _, field := range fields {
		if _, ok := object[field]; !ok {
			t.Errorf("missing %s in %s", field, raw)
		}
	}
}

func TestMihonBrowserLinks(t *testing.T) {
	db, err := catalog.OpenDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := catalog.Open(t.TempDir(), db)
	if err != nil {
		t.Fatal(err)
	}
	key := primaryLibrary(t, lib)
	mux := Handler(lib, nil, nil, nil, nil, nil, nil, nil)
	for _, tc := range []struct{ path, location string }{
		{"/books/book-id", "/#/book/book-id"},
		{"/readlists/42", "/#/readlists/42"},
		{"/series/" + mihonSeriesID(catalog.SeriesRef{LibraryID: key, Series: "A/B #1"}), "/#/library/" + key + "/series/A%2FB%20%231"},
		{"/series/not-an-id", ""},
	} {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest("GET", tc.path, nil))
		status := http.StatusTemporaryRedirect
		if tc.location == "" {
			status = http.StatusNotFound
		}
		if response.Code != status || response.Header().Get("Location") != tc.location {
			t.Errorf("%s: got %d, location %q", tc.path, response.Code, response.Header().Get("Location"))
		}
	}
}
