package catalog

import (
	"context"
	"database/sql"
	"mangagopher/internal/reader"
	"path/filepath"
	"testing"
)

func TestDashboardFiltersBeforeLimiting(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := t.TempDir()
	for _, name := range []string{"A/one.cbz", "A/two.cbz", "B/one.cbz", "Loose.cbz"} {
		fixture(t, root, name)
	}
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	progress, err := reader.New(store.db)
	if err != nil {
		t.Fatal(err)
	}
	books := lib.List()
	if err := progress.Save(7, books[0].ID, 3); err != nil {
		t.Fatal(err)
	}
	if err := progress.Save(8, books[1].ID, 1); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		scope      []int64
		incomplete bool
		count      int
	}{{[]int64{1}, false, 1}, {[]int64{2}, false, 0}, {[]int64{1}, true, 0}} {
		got, err := store.ReadingCards(7, tc.scope, tc.incomplete, 12, 0)
		if err != nil || len(got) != tc.count {
			t.Fatalf("history %+v %v", got, err)
		}
		if len(got) > 0 && got[0].Page != books[0].Pages {
			t.Fatalf("shortened volume has %d pages, history reports page %d", books[0].Pages, got[0].Page)
		}
	}
	recent, err := store.RecentCards(7, []int64{1}, false)
	if err != nil || len(recent) != len(books) {
		t.Fatalf("recent %+v %v", recent, err)
	}
	for _, card := range recent {
		if card.Completed != (card.ID == books[0].ID) {
			t.Fatalf("wrong reader progress %+v", card)
		}
	}
	series, err := store.RecentCards(7, []int64{1}, true)
	if err != nil || len(series) != 2 {
		t.Fatalf("series %+v %v", series, err)
	}
	for _, card := range series {
		if card.Series == "Loose" || card.Completed {
			t.Fatalf("unexpected series card %+v", card)
		}
	}
}

func TestShelfReadingStateUsesCurrentReader(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err = store.db.Exec(shelfSchema); err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.Exec("INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES ('a',1,'S','A','a',2,''),('b',1,'S','B','b',2,''),('c',1,'S','C','c',2,'')"); err != nil {
		t.Fatal(err)
	}
	progress, err := reader.New(store.db)
	if err != nil {
		t.Fatal(err)
	}
	if err = progress.Save(1, "a", 1); err != nil {
		t.Fatal(err)
	}
	if err = progress.Save(1, "b", 2); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		user   int64
		states []string
		total  int
		first  string
	}{
		{1, []string{"unread"}, 1, "c"}, {1, []string{"reading"}, 1, "a"}, {1, []string{"read"}, 1, "b"}, {1, []string{"unread", "reading"}, 2, "a"}, {2, []string{"unread"}, 3, "a"},
	} {
		got, err := store.Shelf(context.Background(), ShelfFilter{Libraries: []int64{1}, UserID: tc.user, States: tc.states, Limit: 1})
		if err != nil || got.Total != tc.total || len(got.Items) != 1 || got.Items[0].ID != tc.first {
			t.Fatalf("%+v: %+v %v", tc, got, err)
		}
	}
}

func TestSeriesReadingEntry(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err = store.db.Exec(shelfSchema); err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.Exec(`INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES ('a',1,'Moon','01','',10,''),('b',1,'Moon','02','',10,''),('c',2,'Moon','00','',10,'')`); err != nil {
		t.Fatal(err)
	}
	progress, err := reader.New(store.db)
	if err != nil {
		t.Fatal(err)
	}
	check := func(user int64, id string, page, read int) {
		t.Helper()
		result, err := store.SeriesReading(SeriesRef{1, "Moon"}, user)
		if err != nil || result.CoverID != "a" || result.BookID != id || result.Page != page || result.Completed != read || result.Total != 2 {
			t.Fatalf("%+v %v", result, err)
		}
	}
	check(1, "a", 0, 0)
	if err = progress.Save(1, "b", 3); err != nil {
		t.Fatal(err)
	}
	check(1, "b", 3, 0)
	check(2, "a", 0, 0)
	if err = progress.Save(1, "b", 10); err != nil {
		t.Fatal(err)
	}
	check(1, "a", 0, 1)
	if err = progress.Save(1, "a", 10); err != nil {
		t.Fatal(err)
	}
	check(1, "", 0, 2)
}

func TestSeriesCoverSelectionAndFallback(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := t.TempDir()
	for _, name := range []string{"Moon/01.cbz", "Moon/02.cbz", "Other/01.cbz"} {
		fixture(t, root, name)
	}
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = reader.New(store.db); err != nil {
		t.Fatal(err)
	}
	books := lib.List()
	ref := SeriesRef{1, "Moon"}
	check := func(id string) {
		t.Helper()
		entry, err := store.SeriesReading(ref, 7)
		if err != nil || entry.CoverID != id {
			t.Fatal(entry, err)
		}
		page, err := store.SeriesPage(context.Background(), []int64{1}, "Moon", 1, 0)
		if err != nil || len(page.Items) != 1 || page.Items[0].CoverID != id {
			t.Fatal(page, err)
		}
		cards, err := store.RecentCards(7, []int64{1}, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, card := range cards {
			if card.Series == "Moon" {
				if card.ID != id {
					t.Fatal(card)
				}
				return
			}
		}
		t.Fatal("missing series")
	}
	if err := store.SetSeriesArtwork(context.Background(), ref, []byte("artwork")); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSeriesArtwork(context.Background(), SeriesRef{2, "Moon"}, []byte("wrong")); err != sql.ErrNoRows {
		t.Fatal(err)
	}
	if artwork, err := store.SeriesArtwork(context.Background(), ref); err != nil || string(artwork) != "artwork" {
		t.Fatal(artwork, err)
	}

	if err := store.SetSeriesCover(ref, books[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSeriesCover(ref, books[2].ID); err == nil {
		t.Fatal("accepted a different series")
	}
	if artwork, err := store.SeriesArtwork(context.Background(), ref); err != nil || len(artwork) != 0 {
		t.Fatal(artwork, err)
	}

	check(books[1].ID)
	if err := store.SetSeriesCover(ref, ""); err != nil {
		t.Fatal(err)
	}
	check(books[0].ID)
	if err := store.SetSeriesCover(ref, books[1].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec("DELETE FROM shelf WHERE id=?", books[1].ID); err != nil {
		t.Fatal(err)
	}
	check(books[0].ID)
}
