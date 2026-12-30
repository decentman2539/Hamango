package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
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

func TestWorkSeriesScopeAndPaging(t *testing.T) {
	path := filepath.Join(t.TempDir(), "work.sqlite")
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
	progress, err := reader.New(db)
	if err != nil {
		t.Fatal(err)
	}
	root, other := t.TempDir(), t.TempDir()
	data, err := os.ReadFile("../archive/testdata/colors.pdf")
	if err != nil {
		t.Fatal(err)
	}
	add := func(dir, title string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, title+".pdf"), append(data, ("\n% "+title+"\n")...), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 25; i++ {
		add(root, fmt.Sprintf("Star Voyage Vol. %d", i))
	}
	add(root, "Star Voyage 02 [DL版]")
	add(root, "North Sea 2")
	add(other, "North Sea 1")
	add(other, "Star Voyage 0 [secret]")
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
	var first string
	for _, b := range lib.List() {
		title := strings.TrimSuffix(b.Source, ".pdf")
		if _, err := lib.SetMetadata(b.ID, catalog.MetadataEdit{Title: &title}); err != nil {
			t.Fatal(err)
		}
		switch title {
		case "Star Voyage Vol. 1", "Star Voyage Vol. 25":
			err = store.Replace(b.ID, []string{"角色:重复"})
		case "Star Voyage 02 [DL版]":
			err = store.Replace(b.ID, []string{"语言:甲"})
		case "Star Voyage 0 [secret]":
			err = store.Replace(b.ID, []string{"原作:隐藏"})
		}
		if err != nil {
			t.Fatal(err)
		}
		if title == "Star Voyage Vol. 1" {
			first = b.ID
			if err := progress.Save(7, b.ID, b.Pages); err != nil {
				t.Fatal(err)
			}
		}
	}
	mux := http.NewServeMux()
	registerShelf(mux, lib, store, nil)
	request := func(path string, admin bool, code int, out any) {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		user := access.User{ID: 7, Admin: admin, Permissions: map[string]bool{primaryLibrary(t, lib): true}}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), scopeKey{}, user)))
		if w.Code != code || out != nil && json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	var list struct {
		Items []struct {
			ID, Name        string
			Count, Editions int
			Cover           catalog.ShelfItem
		}
		Total int
	}
	const pathBase = "/api/work-series"
	request(pathBase, false, 200, &list)
	if list.Total != 1 || len(list.Items) != 1 || list.Items[0].Count != 26 || list.Items[0].Name != "Star Voyage" || list.Items[0].Cover.ID != first || !strings.HasPrefix(list.Items[0].ID, "a") {
		t.Fatalf("restricted listing: %+v", list)
	}
	id := list.Items[0].ID
	request(pathBase+"?q=STAR&tag=角色:重复&tag=语言:甲&excludeTag=原作:隐藏", false, 200, &list)
	if list.Total != 1 || list.Items[0].Count != 26 {
		t.Fatalf("union across editions: %+v", list)
	}
	request(pathBase+"?q=Voyage+02+%5BDL%E7%89%88%5D", false, 200, &list)
	if list.Total != 1 || list.Items[0].ID != id || list.Items[0].Count != 26 || list.Items[0].Editions != 26 {
		t.Errorf("search by full edition title or visible counts: %+v", list)
	}
	request(pathBase+"?q=Voyage+0%20%5Bsecret%5D", false, 200, &list)
	if list.Total != 0 {
		t.Fatal("hidden edition matched")
	}
	request(pathBase+"?q=Voyage+Vol.+25", false, 200, &list)
	if list.Total != 1 {
		t.Fatal("last page title missed")
	}
	request(pathBase+"?tag=原作:隐藏", false, 200, &list)
	if list.Total != 0 {
		t.Fatal("hidden tag matched")
	}
	request(pathBase+"?excludeTag=语言:甲", false, 200, &list)
	if list.Total != 0 {
		t.Fatal("excluded tag on another edition ignored")
	}
	request(pathBase+"?q=VoyaGE", true, 200, &list)
	if list.Total != 1 || list.Items[0].ID != id || list.Items[0].Count != 27 || list.Items[0].Cover.ID == first {
		t.Fatalf("admin search: %+v", list)
	}
	request(pathBase+"?q=north", true, 200, &list)
	if list.Total != 1 {
		t.Fatalf("missing cross-library series: %+v", list)
	}
	request(pathBase+"/"+list.Items[0].ID, false, 404, nil)
	request(pathBase+"?page=0", false, 400, nil)
	request(pathBase+"/"+id+"?page=bad", false, 400, nil)
	var detail struct {
		ID, Name string
		Tags     []string
		catalog.ShelfPage
	}
	request(pathBase+"/"+id, false, 200, &detail)
	if strings.Join(detail.Tags, ",") != "角色:重复,语言:甲" {
		t.Fatal("visible tags", detail.Tags)
	}
	if detail.ID != id || detail.Name != "Star Voyage" || len(detail.Items) != 24 || detail.Total != 26 || !detail.Items[0].Completed || detail.Items[10].Title != "Star Voyage Vol. 10" {
		t.Fatalf("wrong detail: %+v", detail)
	}
	request(pathBase+"/"+id+"?editions=all", false, 200, &detail)
	if detail.Total != 26 || len(detail.Items) != 24 {
		t.Fatal("missing visible edition", detail.Total)
	}
	request(pathBase+"/"+id+"?page=2", false, 200, &detail)
	if len(detail.Items) != 2 || detail.Items[1].Title != "Star Voyage Vol. 25" {
		t.Fatalf("wrong final page: %+v", detail)
	}
	request(pathBase+"/"+id+"?pageSize=25", false, 200, &detail)
	if len(detail.Items) != 25 || detail.Total != 26 || detail.Items[24].Title != "Star Voyage Vol. 24" {
		t.Fatal("wrong first grid page", len(detail.Items), detail.Total)
	}
	request(pathBase+"/"+id+"?pageSize=25&page=2", false, 200, &detail)
	if len(detail.Items) != 1 || detail.Items[0].Title != "Star Voyage Vol. 25" {
		t.Fatal("wrong grid offset", detail.Items)
	}
	request(pathBase+"/"+id+"?pageSize=114&editions=all", false, 200, &detail)
	if len(detail.Items) != 26 || detail.Total != 26 {
		t.Fatal("wrong visible editions", len(detail.Items), detail.Total)
	}
	for _, bad := range []string{"", "0", "1.5", "513", "25&pageSize=36"} {
		request(pathBase+"?pageSize="+bad, false, 400, nil)
	}
	var rec []catalog.Recommendation
	request("/api/books/"+first+"/recommendations?limit=2", false, 200, &rec)
	if len(rec) != 2 || rec[0].Reason != "series" || rec[0].CollectionID != id || rec[1].Title == rec[0].Title || !strings.Contains(rec[1].Title, "2") {
		t.Fatalf("wrong series recommendations: %+v", rec)
	}
}
