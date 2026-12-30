package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
	"hamango/internal/reader"
)

func TestRecommendationScope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := catalog.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := catalog.OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err = reader.New(db); err != nil {
		t.Fatal(err)
	}
	root, other := t.TempDir(), t.TempDir()
	data, err := os.ReadFile("../archive/testdata/colors.pdf")
	if err != nil {
		t.Fatal(err)
	}
	for file, dir := range map[string]string{"Moon.pdf": root, "Moon 2.pdf": root, "Moon 3.pdf": root, "[A] Moon 1.pdf": other} {
		if err = os.WriteFile(filepath.Join(dir, file), append(data, ("\n% "+file+"\n")...), 0600); err != nil {
			t.Fatal(err)
		}
	}
	lib, err := catalog.Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	if _, err := lib.UpdateLibrary(primaryLibrary(t, lib), catalog.LibraryPatch{AutoCollections: &enabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.AddLibrary("Other", other, true); err != nil {
		t.Fatal(err)
	}
	books := map[string]string{}
	for _, b := range lib.List() {
		title := b.Source[:len(b.Source)-len(".pdf")]
		if _, err := lib.SetMetadata(b.ID, catalog.MetadataEdit{Title: &title}); err != nil {
			t.Fatal(err)
		}
		books[title] = b.ID
	}
	mux := http.NewServeMux()
	registerShelf(mux, lib, store, nil)
	request := func(title, query string, admin bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/api/books/"+books[title]+"/recommendations"+query, nil)
		user := access.User{Admin: admin, Permissions: map[string]bool{primaryLibrary(t, lib): true}}
		req = req.WithContext(context.WithValue(req.Context(), scopeKey{}, user))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	for _, sample := range []struct {
		admin bool
		query string
		count int
	}{{true, "", 3}, {false, "", 2}, {false, "?limit=1", 1}} {
		res := request("Moon", sample.query, sample.admin)
		var cards []catalog.Recommendation
		if err = json.Unmarshal(res.Body.Bytes(), &cards); res.Code != 200 || err != nil || len(cards) != sample.count {
			t.Fatalf("bad result %d %s", res.Code, res.Body)
		}
		for _, card := range cards {
			if card.Reason != "series" || card.CollectionID == "" || (!sample.admin && card.ID == books["[A] Moon 1"]) {
				t.Fatal(card)
			}
		}
	}
	if got := request("[A] Moon 1", "", false).Code; got != 404 {
		t.Fatal(got)
	}
	for _, query := range []string{"?limit=-1", "?limit=0", "?limit=25", "?limit=bad"} {
		if got := request("Moon", query, false).Code; got != 400 {
			t.Fatal(query, got)
		}
	}
}
