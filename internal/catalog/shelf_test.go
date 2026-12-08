package catalog

import (
	"path/filepath"
	"testing"
)

func TestShelfPagesScopeTagsAndRefresh(t *testing.T) {
	root := t.TempDir()
	for _, file := range []string{"Moon/01.cbz", "Moon/02.cbz", "Moon/03.cbz"} {
		fixture(t, root, file)
	}
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	second := t.TempDir()
	fixture(t, second, "Moon/01.cbz")
	if _, err := lib.AddLibrary("Second", second); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	for _, b := range lib.List() {
		tags := []string{"A", "B"}
		if b.Title == "03" {
			tags = []string{"A"}
		}
		if err := store.Replace(b.ID, tags); err != nil {
			t.Fatal(err)
		}
	}
	q := ShelfFilter{Libraries: []int64{1}, Tags: []string{"A", "B", "A"}, Series: "Moon", Search: "mOoN", Limit: 1, Offset: 1}
	page, err := store.Shelf(q)
	if err != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].Title != "02" {
		t.Fatalf("page %+v %v", page, err)
	}
	q.Libraries = nil
	page, err = store.Shelf(q)
	if err != nil || page.Total != 0 {
		t.Fatalf("empty scope %+v %v", page, err)
	}
}
