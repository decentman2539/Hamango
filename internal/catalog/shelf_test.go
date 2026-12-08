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
		if b.Title == "02" {
			tags = append(tags, "C")
		}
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
	q.Offset = 0
	q.ExcludedTags = []string{"C"}
	page, err = store.Shelf(q)
	if err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].Title != "01" {
		t.Fatalf("exclude C: %+v %v", page, err)
	}
	q.ExcludedTags = []string{"A"}
	page, err = store.Shelf(q)
	if err != nil || page.Total != 0 || len(page.Items) != 0 {
		t.Fatalf("contradictory tags: %+v %v", page, err)
	}
	q.ExcludedTags = nil
	q.Libraries = nil
	page, err = store.Shelf(q)
	if err != nil || page.Total != 0 {
		t.Fatalf("empty scope %+v %v", page, err)
	}
}

func TestBookDetailHasScopedNeighboursAndTags(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := t.TempDir()
	for _, file := range []string{"Moon/01.cbz", "Moon/02.cbz", "Moon/03.cbz"} {
		fixture(t, root, file)
	}
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	second := t.TempDir()
	fixture(t, second, "Moon/02a.cbz")
	if _, err = lib.AddLibrary("Second", second); err != nil {
		t.Fatal(err)
	}
	if _, err = lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	books := lib.List()
	if err = store.Replace(books[1].ID, []string{"tag"}); err != nil {
		t.Fatal(err)
	}
	detail, err := store.Detail(books[1])
	if err != nil || detail.Previous != books[0].ID || detail.Next != books[2].ID || detail.Position != 2 || len(detail.Book.Tags) != 1 {
		t.Fatalf("%+v %v", detail, err)
	}
}

func TestSeriesPageGroupsByLibraryBeforePaging(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := t.TempDir()
	fixture(t, root, "Étoile/01.cbz")
	fixture(t, root, "Étoile/02.cbz")
	fixture(t, root, "星/01.cbz")
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	second := t.TempDir()
	fixture(t, second, "Étoile/03.cbz")
	if _, err = lib.AddLibrary("Second", second); err != nil {
		t.Fatal(err)
	}
	if _, err = lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	page, err := store.SeriesPage([]int64{1, 2}, "éTOILE", 1, 1)
	if err != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].SeriesRef != (SeriesRef{2, "Étoile"}) {
		t.Fatalf("%+v %v", page, err)
	}
	first, err := store.SeriesPage([]int64{1}, "éTOILE", 1, 0)
	if err != nil || len(first.Items) != 1 || first.Items[0].Volumes != 2 || first.Items[0].CoverID != lib.List()[0].ID {
		t.Fatalf("%+v %v", first, err)
	}
	page, err = store.SeriesPage([]int64{1}, "éTOILE", 1, 1)
	if err != nil || page.Total != 1 || len(page.Items) != 0 {
		t.Fatalf("%+v %v", page, err)
	}
}

func TestBookCardsPreserveVisibleOrder(t *testing.T) {
	lib := Library{books: []Book{{ID: "a", LibraryID: 1}, {ID: "b", LibraryID: 1}, {ID: "c", LibraryID: 2}}, byID: map[string]int{"a": 0, "b": 1, "c": 2}}
	cards := lib.BookCards([]string{"b", "missing", "c", "a"}, func(id int64) bool { return id == 1 })
	if len(cards) != 2 || cards[0].ID != "b" || cards[1].ID != "a" {
		t.Fatalf("%+v", cards)
	}
}

func TestShelfSortBeforePagination(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := t.TempDir()
	fixture(t, root, "A/Z.cbz")
	fixture(t, root, "B/A.cbz")
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	books := lib.List()
	if _, err := store.db.Exec("UPDATE discovery SET added=100 WHERE book_id=?", books[0].ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		sort   string
		offset int
		want   string
	}{
		{"title", 0, "A"}, {"title-desc", 0, "Z"}, {"title-desc", 1, "A"}, {"newest", 0, "A"},
	} {
		page, err := store.Shelf(ShelfFilter{Libraries: []int64{1}, Sort: tc.sort, Offset: tc.offset, Limit: 1})
		if err != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].Title != tc.want {
			t.Fatalf("%+v: %+v %v", tc, page, err)
		}
	}
}

func TestShelfTagSearchScopesAndContinues(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.db.Exec(shelfSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec("INSERT INTO shelf VALUES ('a',1,'S','A','a',2,''),('b',2,'S','B','b',2,'')"); err != nil {
		t.Fatal(err)
	}
	if err := store.Replace("a", []string{"Café", "night CAFÉ", "sun"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Replace("b", []string{"Café secret"}); err != nil {
		t.Fatal(err)
	}
	first, err := store.ShelfTags([]int64{1}, "CAFÉ", "", 1)
	if err != nil || !first.HasMore || len(first.Items) != 1 || first.Items[0] != "Café" {
		t.Fatalf("%+v %v", first, err)
	}
	next, err := store.ShelfTags([]int64{1}, "CAFÉ", first.Items[0], 1)
	if err != nil || next.HasMore || len(next.Items) != 1 || next.Items[0] != "night CAFÉ" {
		t.Fatalf("%+v %v", next, err)
	}
}

func TestNumericVolumeOrder(t *testing.T) {
	root := t.TempDir()
	for _, title := range []string{"10", "2", "1", "第11卷", "第3卷"} {
		fixture(t, root, "Moon/"+title+".cbz")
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
	page, err := store.Shelf(ShelfFilter{Libraries: []int64{1}, Series: "Moon", Limit: 5})
	if err != nil || len(page.Items) != 5 {
		t.Fatal(page, err)
	}
	for i, want := range []string{"1", "2", "第3卷", "10", "第11卷"} {
		b := page.Items[i]
		if b.Title != want {
			t.Fatalf("position %d: got %s, want %s", i+1, b.Title, want)
		}
		book, _ := lib.Lookup(b.ID)
		detail, err := store.Detail(book)
		if err != nil || detail.Position != i+1 || (i > 0 && detail.Previous != page.Items[i-1].ID) || (i+1 < len(page.Items) && detail.Next != page.Items[i+1].ID) {
			t.Fatal(detail, err)
		}
	}
}
