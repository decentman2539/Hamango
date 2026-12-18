package catalog

import (
	"context"
	"testing"
)

func TestSeriesFavoritesFolderNamedLikeCollectionID(t *testing.T) {
	s, lib, root, id, _ := recommendationFixture(t)
	c, err := NewCollections(s.db)
	if err != nil {
		t.Fatal(err)
	}
	key, err := c.ChangeManualSeries(s, ReadList{Name: "Orbit", Books: []string{id}}, false)
	if err != nil {
		t.Fatal(err)
	}
	workFixture(t, root, key+"/Sky.cbz")
	book, _ := lib.Lookup(id)
	if _, err := lib.ScanLibrary(book.LibraryID, false); err != nil {
		t.Fatal(err)
	}
	service := PersonalShelf{Tags: s, Library: lib, Collections: c, User: 1, CanRead: func(string) bool { return true }}
	ctx := context.Background()
	yes := true
	for _, target := range []SeriesTarget{{ID: key}, {Folder: &SeriesRef{LibraryID: book.LibraryID, Series: key}}} {
		if _, err := service.Favorite(ctx, target, &yes); err != nil {
			t.Fatal(err)
		}
	}
	items, total, err := service.Page(ctx, nil, "favorite", "series", CollectionFilter{}, 1, 1)
	if err != nil || total != 2 || len(items) != 1 || items[0].(FavoriteSeries).ID != key {
		t.Fatalf("folder hid a different favorite on page two: %d, %v, %v", total, items, err)
	}
}

func TestSeriesFavoritesRegroup(t *testing.T) {
	s, lib, _, _, _ := recommendationFixture(t)
	ctx := context.Background()
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	idx := &s.recommendations
	var books []*indexedBook
	for i, title := range []string{"Moon 1", "Moon 2", "Luna 1", "Luna 2", "Luna 3"} {
		books = append(books, indexRecommendation(recommendationInput{id: string(rune('a' + i)), title: title, library: "A"}, nil))
	}
	if err := idx.publish(ctx, books, nil, true); err != nil {
		t.Fatal(err)
	}
	service := PersonalShelf{Tags: s, Library: lib, User: 1, CanRead: func(string) bool { return true }}
	a, b := SeriesTarget{ID: books[0].workID}, SeriesTarget{ID: books[2].workID}
	yes, no := true, false
	check := func(target SeriesTarget, set *bool, want bool) {
		t.Helper()
		got, err := service.Favorite(ctx, target, set)
		if err != nil || got != want {
			t.Fatalf("favorite %v, %v", got, err)
		}
	}
	check(a, &yes, true)
	merge := func() { idx.links = map[string][]workLink{a.ID: {{books[0], books[2]}}, b.ID: {{books[2], books[0]}}} }
	merge()
	check(b, nil, true)
	idx.links = nil
	check(b, &yes, true)
	merge()
	page, total, err := service.Page(ctx, nil, "favorite", "series", CollectionFilter{Query: "moon"}, 0, 1)
	if err != nil || total != 1 || len(page) != 1 || page[0].(FavoriteSeries).ID != b.ID || page[0].(FavoriteSeries).Count != 5 {
		t.Fatalf("regrouped: %v %d %v", page, total, err)
	}
	check(b, &no, false)
	idx.links = nil
	check(a, nil, false)
	check(b, nil, false)
}
