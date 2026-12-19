package catalog

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"hamango/internal/reader"
)

func TestMixedSeriesPageTracksLibraryKinds(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.db.Exec(shelfSchema + `
INSERT INTO shelf(id,library_id,series,title,search,pages,modified,loose) VALUES
 ('other','B0000002','Alpha','Alpha','alpha',3,'other',1);`); err != nil {
		t.Fatal(err)
	}
	check := func(q ShelfFilter, series, books int, want ...SeriesCard) {
		t.Helper()
		q.Libraries, q.Mixed, q.IncludeProgress, q.UserID = []string{testLibrary}, true, true, 7
		page, err := store.FilteredSeriesPage(context.Background(), q)
		if err != nil || page.MixedTotals == nil || page.SeriesTotal != series || page.BookTotal != books ||
			page.Total != series+books || !slices.Equal(page.Items, want) {
			t.Fatalf("filter %+v: page %+v, totals %+v, err %v; want %d series, %d books, items %+v", q, page, page.MixedTotals, err, series, books, want)
		}
	}
	all := ShelfFilter{Limit: 24}
	check(all, 0, 0)
	if _, err := store.db.Exec(`INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES
 ('a1','A0000001','Alpha','1','match',3,'first'),
 ('a2','A0000001','Alpha','2','cover',3,'second'),
 ('b','A0000001','Beta','1','match',3,'third')`); err != nil {
		t.Fatal(err)
	}
	alpha := SeriesCard{SeriesRef: SeriesRef{testLibrary, "Alpha"}, Volumes: 2, CoverID: "a2", Modified: "second"}
	beta := SeriesCard{SeriesRef: SeriesRef{testLibrary, "Beta"}, Volumes: 1, CoverID: "b", Modified: "third"}
	if err := store.SetSeriesCover(alpha.SeriesRef, "a2"); err != nil {
		t.Fatal(err)
	}
	// Only loose cards need the reader's completion state.
	check(all, 2, 0, alpha, beta)
	check(ShelfFilter{Sort: "volumes-asc", Limit: 1}, 2, 0, beta)
	check(ShelfFilter{Sort: "name-desc", Limit: 1, Offset: 1}, 2, 0, alpha)
	check(ShelfFilter{Limit: 1, Offset: 2}, 2, 0)
	filtered := alpha
	filtered.Volumes = 1
	check(ShelfFilter{Initial: "A", Search: "match", Limit: 1}, 1, 0, filtered)

	progress, err := reader.New(store.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO shelf(id,library_id,series,title,search,pages,modified,loose)
 VALUES ('root','A0000001','Alpha','Zulu','zulu',3,'fourth',1)`); err != nil {
		t.Fatal(err)
	}
	if err := progress.Save(7, "root", 3); err != nil {
		t.Fatal(err)
	}
	loose := SeriesCard{SeriesRef: alpha.SeriesRef, Volumes: 1, CoverID: "root", BookID: "root", Title: "Zulu", Modified: "fourth", Pages: 3, Completed: true}
	check(all, 2, 1, alpha, beta, loose)
	check(ShelfFilter{Initial: "Z", Limit: 1}, 0, 1, loose)
	if _, err := store.db.Exec("DELETE FROM shelf WHERE id='root'"); err != nil {
		t.Fatal(err)
	}
	check(all, 2, 0, alpha, beta)
}

func TestSeriesWithLooseNamesake(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"A/1.cbz", "A/2.cbz", "A.cbz", "B/1.cbz", "C.cbz"} {
		fixture(t, root, name)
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
	books := map[string]Book{}
	for _, b := range lib.List() {
		books[b.Source] = b
	}
	ctx := context.Background()
	loose := books["A.cbz"]
	t.Run("per-reader completion", func(t *testing.T) {
		progress, err := reader.New(store.db)
		if err != nil {
			t.Fatal(err)
		}
		if err := progress.Save(7, loose.ID, loose.Pages); err != nil {
			t.Fatal(err)
		}
		check := func(user int64, want bool) {
			t.Helper()
			q := ShelfFilter{Libraries: []string{lib.primaryID}, Limit: 10, Mixed: true, UserID: user, IncludeProgress: true}
			mixed, err := store.FilteredSeriesPage(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			q.Mixed = false
			flat, err := store.Shelf(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			for _, card := range flat.Items {
				if card.Completed != (want && card.ID == loose.ID) {
					t.Errorf("flat: %+v", card)
				}
			}
			for _, card := range mixed.Items {
				if card.Completed != (want && card.BookID == loose.ID) {
					t.Errorf("mixed: %+v", card)
				}
			}
		}
		check(7, true)
		check(8, false)
		if err := progress.Reset(7, loose.ID); err != nil {
			t.Fatal(err)
		}
		check(7, false)
	})
	filter := ShelfFilter{Libraries: []string{lib.primaryID}, Limit: 2, Mixed: true, Sort: "name-asc"}
	first, err := store.FilteredSeriesPage(ctx, filter)
	if err != nil || first.Total != 4 || first.MixedTotals == nil || first.SeriesTotal != 2 || first.BookTotal != 2 || len(first.Items) != 2 || first.Items[0].Volumes != 2 || first.Items[0].BookID != "" || first.Items[1].BookID != loose.ID || first.Items[1].Title != "A" || first.Items[1].Pages != 1 || first.Items[1].CoverID != loose.ID {
		t.Fatalf("first page: %+v %v", first, err)
	}
	filter.Offset = 2
	second, err := store.FilteredSeriesPage(ctx, filter)
	if err != nil || len(second.Items) != 2 || second.Items[0].Series != "B" || second.Items[0].BookID != "" || second.Items[1].BookID != books["C.cbz"].ID {
		t.Fatalf("second page: %+v %v", second, err)
	}
	filter.Offset = 0
	filter.Search = "2"
	one, err := store.FilteredSeriesPage(ctx, filter)
	if err != nil || one.Total != 1 || one.SeriesTotal != 1 || one.BookTotal != 0 || one.Items[0].Volumes != 1 || one.Items[0].BookID != "" {
		t.Fatalf("filtered: %+v %v", one, err)
	}
	if _, err := store.db.Exec("UPDATE shelf SET title='Zenith' WHERE id=?", loose.ID); err != nil {
		t.Fatal(err)
	}
	filter.Search, filter.Initial = "", "Z"
	edited, err := store.FilteredSeriesPage(ctx, filter)
	if err != nil || edited.Total != 1 || edited.Items[0].Title != "Zenith" {
		t.Fatalf("edited title: %+v %v", edited, err)
	}
	filter.Initial, filter.Sort = "", "name-desc"
	edited, err = store.FilteredSeriesPage(ctx, filter)
	if err != nil || edited.Items[0].BookID != loose.ID {
		t.Fatalf("edited title order: %+v %v", edited, err)
	}
	page, err := store.Shelf(ctx, ShelfFilter{Libraries: []string{lib.primaryID}, Series: "A", Limit: 10})
	if err != nil || page.Total != 2 {
		t.Errorf("directory: %+v %v", page, err)
	}
	for _, name := range []string{"A.cbz", "A/2.cbz"} {
		d, err := store.Detail(books[name])
		if err != nil || d.Next != "" || (name == "A.cbz" && d.Previous != "") {
			t.Errorf("%s: %+v %v", name, d, err)
		}
	}
	progress, err := reader.New(store.db)
	if err != nil {
		t.Fatal(err)
	}
	if err := progress.Save(1, loose.ID, 1); err != nil {
		t.Fatal(err)
	}
	ref := SeriesRef{lib.primaryID, "A"}
	entry, err := store.SeriesReading(ref, 1)
	if err != nil || entry.Total != 2 || entry.Completed != 0 || entry.BookID != books["A/1.cbz"].ID {
		t.Errorf("reading: %+v %v", entry, err)
	}
	if err := progress.MarkSeries(1, lib.primaryID, "A", false); err != nil {
		t.Fatal(err)
	}
	if got, err := progress.RecordedPage(1, loose.ID); err != nil || got != 1 {
		t.Errorf("loose progress: %d %v", got, err)
	}
}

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
	if _, err := lib.AddLibrary("Second", second, true); err != nil {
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
	q := ShelfFilter{Libraries: []string{lib.primaryID}, Tags: []string{"A", "B", "A"}, Series: "Moon", Search: "mOoN", Limit: 1, Offset: 1}
	page, err := store.Shelf(context.Background(), q)
	if err != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].Title != "02" {
		t.Fatalf("page %+v %v", page, err)
	}
	q.Offset = 0
	q.ExcludedTags = []string{"C"}
	page, err = store.Shelf(context.Background(), q)
	if err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].Title != "01" {
		t.Fatalf("exclude C: %+v %v", page, err)
	}
	q.ExcludedTags = []string{"A"}
	page, err = store.Shelf(context.Background(), q)
	if err != nil || page.Total != 0 || len(page.Items) != 0 {
		t.Fatalf("contradictory tags: %+v %v", page, err)
	}
	q.ExcludedTags = nil
	q.Libraries = nil
	page, err = store.Shelf(context.Background(), q)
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
	if _, err = lib.AddLibrary("Second", second, true); err != nil {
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
	fixture(t, root, "maple/01.cbz")
	fixture(t, root, "Moon/01.cbz")
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	second := t.TempDir()
	fixture(t, second, "Étoile/03.cbz")
	added, err := lib.AddLibrary("Second", second, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	page, err := store.SeriesPage(context.Background(), []string{lib.primaryID, added.ID}, "éTOILE", 1, 1)
	if err != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].SeriesRef != (SeriesRef{max(added.ID, lib.primaryID), "Étoile"}) {
		t.Fatalf("%+v %v", page, err)
	}
	var coverID string
	for _, book := range lib.List() {
		if book.LibraryID == lib.primaryID && book.Source == "Étoile/01.cbz" {
			coverID = book.ID
			break
		}
	}
	if coverID == "" {
		t.Fatal("missing first Étoile volume")
	}

	first, err := store.SeriesPage(context.Background(), []string{lib.primaryID}, "éTOILE", 1, 0)
	if err != nil || len(first.Items) != 1 || first.Items[0].Volumes != 2 || first.Items[0].CoverID != coverID {
		t.Fatalf("%+v %v", first, err)
	}
	page, err = store.SeriesPage(context.Background(), []string{lib.primaryID}, "éTOILE", 1, 1)
	if err != nil || page.Total != 1 || len(page.Items) != 0 {
		t.Fatalf("%+v %v", page, err)
	}
	initial, err := store.FilteredSeriesPage(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID, added.ID}, Initial: "#", Limit: 1})
	if err != nil || initial.Total != 3 || len(initial.Items) != 1 {
		t.Fatalf("initial group: %+v, %v", initial, err)
	}
	initial, err = store.FilteredSeriesPage(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID}, Initial: "Z", Limit: 1})
	if err != nil || initial.Total != 0 {
		t.Fatalf("initial Z: %+v, %v", initial, err)
	}

	for offset, name := range []string{"Moon", "maple"} {
		p, err := store.FilteredSeriesPage(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID}, Initial: "M", Limit: 1, Offset: offset})
		if err != nil || p.Total != 2 || len(p.Items) != 1 || p.Items[0].Series != name {
			t.Fatalf("initial M, offset %d: %+v, %v", offset, p, err)
		}
	}

	expected := 2
	for _, libraryID := range []string{lib.primaryID, added.ID} {
		ref := SeriesRef{libraryID, "Étoile"}
		if err := store.SaveSeriesMetadata(ref, SeriesMetadata{TotalBookCount: &expected}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		complete  string
		libraryID string
	}{{"true", lib.primaryID}, {"false", added.ID}} {
		filter := ShelfFilter{Libraries: []string{lib.primaryID, added.ID}, Search: "éTOILE", Complete: tc.complete, Limit: 24}
		page, err := store.FilteredSeriesPage(context.Background(), filter)
		if err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].LibraryID != tc.libraryID {
			t.Fatalf("complete=%s: %+v, %v", tc.complete, page, err)
		}
	}
}

func TestBookCardsPreserveVisibleOrder(t *testing.T) {
	lib := Library{books: []Book{{ID: "a", LibraryID: testLibrary}, {ID: "b", LibraryID: testLibrary}, {ID: "c", LibraryID: testOtherLibrary}}, byID: map[string]int{"a": 0, "b": 1, "c": 2}}
	cards := lib.BookCards([]string{"b", "missing", "c", "a"}, func(id string) bool { return id == testLibrary })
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
	date := "2024-02-29"
	for _, book := range books {
		if book.Title == "A" {
			if _, err := lib.SetMetadata(book.ID, MetadataEdit{ReleaseDate: &date}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := store.db.Exec(`UPDATE archive_analysis SET bytes=100 WHERE relative='A/Z.cbz';
UPDATE archive_analysis SET bytes=50 WHERE relative='B/A.cbz';
UPDATE shelf SET pages=9,modified='2025-01-02' WHERE title='Z';
UPDATE shelf SET pages=2,modified='2025-01-01' WHERE title='A';
CREATE TABLE progress(user_id INTEGER,book_id TEXT,page INTEGER,read_at INTEGER,PRIMARY KEY(user_id,book_id));
INSERT INTO progress SELECT 1,id,1,10 FROM shelf WHERE title='Z';
INSERT INTO progress SELECT 2,id,1,20 FROM shelf WHERE title='A';`); err != nil {
		t.Fatal(err)
	}
	filtered, err := store.Shelf(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID}, ReleaseYears: []string{"2024", "2023"}, Limit: 1})
	if err != nil || filtered.Total != 1 || len(filtered.Items) != 1 || filtered.Items[0].Title != "A" {
		t.Fatalf("release year filter: %+v, %v", filtered, err)
	}

	for _, tc := range []struct {
		sort   string
		offset int
		want   string
	}{
		{"title", 0, "A"}, {"title-desc", 0, "Z"}, {"title-desc", 1, "A"}, {"newest", 0, "A"},
		{"release-asc", 0, "A"}, {"release-desc", 0, "A"}, {"pages-asc", 0, "A"}, {"pages-desc", 0, "Z"},
		{"updated-asc", 0, "A"}, {"updated-desc", 0, "Z"},
		{"read-asc", 0, "Z"}, {"read-desc", 0, "Z"},
		{"file-name-asc", 0, "A"}, {"file-name-desc", 0, "Z"},
		{"file-size-asc", 0, "A"}, {"file-size-desc", 0, "Z"},
	} {
		page, err := store.Shelf(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID}, UserID: 1, Sort: tc.sort, Offset: tc.offset, Limit: 1})
		if err != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].Title != tc.want {
			t.Fatalf("%+v: %+v %v", tc, page, err)
		}
		if expected, ok := map[string]string{"release-asc": "2024-02-29", "read-asc": "10", "file-size-desc": "100", "updated-asc": "1735689600000"}[tc.sort]; ok && page.Items[0].SortValue != expected {
			t.Errorf("%s: %+v", tc.sort, page.Items[0])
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
	if _, err := store.db.Exec("INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES ('a','A0000001','S','A','a',2,''),('b','B0000002','S','B','b',2,''),('c','A0000001','Other','C','c',2,'')"); err != nil {
		t.Fatal(err)
	}
	if err := store.Replace("a", []string{"Café", "night CAFÉ", "sun"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Replace("b", []string{"Café secret"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Replace("c", []string{"Café other series"}); err != nil {
		t.Fatal(err)
	}
	first, err := store.ShelfTags(context.Background(), []string{testLibrary}, "S", "CAFÉ", "", 1)
	if err != nil || !first.HasMore || len(first.Items) != 1 || first.Items[0] != "Café" {
		t.Fatalf("%+v %v", first, err)
	}
	next, err := store.ShelfTags(context.Background(), []string{testLibrary}, "S", "CAFÉ", first.Items[0], 1)
	if err != nil || next.HasMore || len(next.Items) != 1 || next.Items[0] != "night CAFÉ" {
		t.Fatalf("%+v %v", next, err)
	}
}

func TestNumericVolumeOrder(t *testing.T) {
	root := t.TempDir()
	for _, title := range []string{"10", "2", "1", "第11卷", "第3卷", "Special"} {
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
	page, err := store.Shelf(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID}, Series: "Moon", Limit: 6})
	if err != nil || len(page.Items) != 6 {
		t.Fatal(page, err)
	}
	for i, want := range []string{"1", "2", "第3卷", "10", "第11卷", "Special"} {
		b := page.Items[i]
		if b.Title != want {
			t.Fatalf("position %d: got %s, want %s", i+1, b.Title, want)
		}
		book, _ := lib.Lookup(b.ID)
		detail, err := store.Detail(book)
		var previous, next string
		if i > 0 {
			previous = page.Items[i-1].ID
		}
		if i+1 < len(page.Items) {
			next = page.Items[i+1].ID
		}
		if err != nil || detail.Position != i+1 || detail.Previous != previous || detail.Next != next {
			t.Fatal(detail, err)
		}
	}
}

func TestVolumeKeyExactDecimals(t *testing.T) {
	ordered := []string{"0", "1.05", "1.5", "1.5001", "2", "999999999999999999999", "1000000000000000000000"}
	previous := ""
	for _, number := range ordered {
		key := volumeKey(number)
		if !key.Valid || key.String <= previous {
			t.Fatalf("%q did not sort after the previous number: %+v", number, key)
		}
		previous = key.String
	}
	if volumeKey("0001.500") != volumeKey("1.5") {
		t.Fatal("equivalent decimals have different keys")
	}
	for _, invalid := range []string{"", "-1", "1e2", "1.", "1.2.3"} {
		if volumeKey(invalid).Valid {
			t.Fatalf("accepted %q", invalid)
		}
	}
}

func TestSeriesPageFiltersBeforeGrouping(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := t.TempDir()
	for _, name := range []string{"A/01.cbz", "A/02.cbz", "B/01.cbz"} {
		fixture(t, root, name)
	}
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	for _, book := range lib.List() {
		tags := []string{"keep"}
		if book.Series == "B" || book.Source == "A/02.cbz" {
			tags = append(tags, "hide")
		}
		if err := store.Replace(book.ID, tags); err != nil {
			t.Fatal(err)
		}
	}
	total := 2
	if err := store.SaveSeriesMetadata(SeriesRef{LibraryID: lib.primaryID, Series: "A"}, SeriesMetadata{TotalBookCount: &total}); err != nil {
		t.Fatal(err)
	}
	complete, err := store.FilteredSeriesPage(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID}, Search: "01", Complete: "true", Limit: 24})
	if err != nil || complete.Total != 1 || complete.Items[0].Series != "A" {
		t.Fatalf("complete series: %+v, %v", complete, err)
	}

	total = 3
	if err := store.SaveSeriesMetadata(SeriesRef{LibraryID: lib.primaryID, Series: "A"}, SeriesMetadata{TotalBookCount: &total}); err != nil {
		t.Fatal(err)
	}
	incomplete, err := store.FilteredSeriesPage(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID}, Complete: "false", Limit: 24})
	if err != nil || incomplete.Total != 1 || incomplete.Items[0].Series != "A" {
		t.Fatalf("incomplete series: %+v, %v", incomplete, err)
	}

	result, err := store.FilteredSeriesPage(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID}, Search: "01", Tags: []string{"keep"}, ExcludedTags: []string{"hide"}, Limit: 1})
	if err != nil || result.Total != 1 || len(result.Items) != 1 || result.Items[0].Series != "A" || result.Items[0].Volumes != 1 {
		t.Fatalf("filtered series: %+v, %v", result, err)
	}
}

func TestSeriesSortBeforePagination(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_, err = store.db.Exec(shelfSchema + `INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES ('a','A0000001','Alpha','A','match',2,'2026-12-01'),('b','A0000001','Zulu','B','match',2,'2026-12-03'),('c','B0000002','Zulu','C','match',2,'2026-12-03'),('d','B0000002','Other','D','excluded',2,''),('e','A0000001','Zulu','E','match',2,'2026-12-02'),('f','A0000001','Alpha','F','excluded',2,''),('g','A0000001','Alpha','G','excluded',2,'');
CREATE TABLE discovery(book_id TEXT PRIMARY KEY,added INTEGER NOT NULL) WITHOUT ROWID;
INSERT INTO discovery VALUES ('a',20),('b',30),('e',10),('f',1);
CREATE TABLE progress(user_id INTEGER,book_id TEXT,page INTEGER,read_at INTEGER,PRIMARY KEY(user_id,book_id));
INSERT INTO progress VALUES (1,'a',1,10),(1,'b',1,5),(1,'e',1,20),(1,'f',1,30),(2,'c',1,40);`)
	if err != nil {
		t.Fatal(err)
	}
	for sort, want := range map[string][]string{"": {"a", "b", "c"}, "name-asc": {"a", "b", "c"}, "name-desc": {"b", "c", "a"}, "updated-desc": {"b", "c", "a"}, "updated-asc": {"a", "b", "c"}, "volumes-desc": {"b", "a", "c"}, "volumes-asc": {"a", "c", "b"}, "added-desc": {"a", "b", "c"}, "added-asc": {"b", "a", "c"}, "read-desc": {"b", "a", "c"}, "read-asc": {"a", "b", "c"}} {
		for offset, id := range want {
			page, err := store.FilteredSeriesPage(context.Background(), ShelfFilter{Libraries: []string{testLibrary, testOtherLibrary}, Search: "match", UserID: 1, Sort: sort, Limit: 1, Offset: offset})
			if err != nil || page.Total != 3 || len(page.Items) != 1 || page.Items[0].CoverID != id {
				t.Fatalf("sort %q offset %d: got %+v, %v; want %s", sort, offset, page, err, id)
			}
			if sort == "added-asc" || sort == "read-desc" {
				expected := map[string]string{"a": "20", "b": "10"}[id]
				if sort == "read-desc" {
					expected = map[string]string{"a": "10", "b": "20"}[id]
				}
				if page.Items[0].SortValue != expected {
					t.Errorf("%s: %+v, want %q", sort, page.Items[0], expected)
				}
			}
		}
	}
	collections, err := NewCollections(store.db)
	if err != nil {
		t.Fatal(err)
	}
	collection := Collection{Name: "Selected", Series: []SeriesRef{{testLibrary, "Zulu"}, {testOtherLibrary, "Zulu"}, {testLibrary, "Alpha"}}}
	if err := collections.Save(&collection); err != nil {
		t.Fatal(err)
	}
	for offset, want := range []string{"Zulu", "Alpha"} {
		page, err := store.FilteredSeriesPage(context.Background(), ShelfFilter{Libraries: []string{testLibrary}, CollectionID: collection.ID, Sort: "collection", Limit: 1, Offset: offset})
		if err != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].Series != want {
			t.Fatalf("collection page %d: %+v, %v", offset, page, err)
		}
	}

	filter := ShelfFilter{Libraries: []string{testLibrary, testOtherLibrary}, Search: "match", Sort: "random-1234abcd", Limit: 3}
	full, err := store.FilteredSeriesPage(context.Background(), filter)
	if err != nil || full.Total != 3 || len(full.Items) != 3 {
		t.Fatalf("random series: %+v, %v", full, err)
	}
	filter.Limit = 1
	for offset, want := range full.Items {
		filter.Offset = offset
		page, err := store.FilteredSeriesPage(context.Background(), filter)
		if err != nil || len(page.Items) != 1 || page.Items[0].CoverID != want.CoverID {
			t.Fatalf("random offset %d: got %+v, %v; want %s", offset, page, err, want.CoverID)
		}
	}

}

func TestCatalogQueriesHonorCancellation(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.db.Exec(shelfSchema); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	filter := ShelfFilter{Libraries: []string{testLibrary}, Search: "volume", Limit: 24}
	if _, err := store.Shelf(ctx, filter); !errors.Is(err, context.Canceled) {
		t.Errorf("shelf: %v", err)
	}
	if _, err := store.FilteredSeriesPage(ctx, filter); !errors.Is(err, context.Canceled) {
		t.Errorf("series: %v", err)
	}
	if _, err := store.ShelfTags(ctx, filter.Libraries, "", "tag", "", 24); !errors.Is(err, context.Canceled) {
		t.Errorf("tags: %v", err)
	}
	if _, err := store.Shelf(context.Background(), filter); err != nil {
		t.Fatalf("subsequent shelf query: %v", err)
	}
}
