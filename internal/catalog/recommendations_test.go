package catalog

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"mangagopher/internal/reader"
)

func TestRecommendationTitle(t *testing.T) {
	for input, want := range map[string]string{
		"(C100) [乱視と君と。 (santa)] 彼女催眠 [中国翻訳] [2325581]": "彼女催眠",
		"（C102）【星社（A）】 彼女催眠２ [中国翻訳] [DL版] [2989747]":    "彼女催眠2",
		"[Studio] 青い空 (原作名) [翻訳]":                       "青い空",
		"North (New) Star":    "northnewstar",
		"【星の海】":               "星の海",
		"[書名] [12345]":        "書名",
		"(C99) [作者] [123456]": "",
		"青空（２） [翻訳]":          "青空2",
		"第12卷":                "",
		"01":                  "",
		"ＡＢＣ・星空":              "abc星空",
	} {
		if got := recommendationTitle(input); got != want {
			t.Errorf("%q = %q, want %q", input, got, want)
		}
	}
}

func TestRecommendations(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	progress, err := reader.New(store.db)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for name, entry := range map[string][2]string{
		"source":   {"(C100) [Studio] 星の航海 [翻訳] [123456]", "Aki, Sam"},
		"exact":    {"[B] 星の航海 [789123]", ""},
		"next":     {"星の航海２", ""},
		"extra":    {"星の航海 番外編", ""},
		"writer":   {"夏の午後", "sam"},
		"artist":   {"River", ""},
		"group":    {"Forest", ""},
		"tags":     {"Castle", ""},
		"partial":  {"音楽会", ""},
		"opposite": {"(C100) [Studio] 無関係 [翻訳] [123456]", ""},
		"noise":    {"Newspaper", ""},
	} {
		metadataBook(t, filepath.Join(root, name+".cbz"), entry[0], entry[1])
	}
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	hidden := t.TempDir()
	fixture(t, hidden, "星の航海.cbz")
	second, err := lib.AddLibrary("Other", hidden, true)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, book := range lib.List() {
		ids[book.Source] = book.ID
	}
	id := func(name string) string { return ids[name+".cbz"] }
	for name, tags := range map[string][]string{
		"source":   {"团队:Studio", "女性:a", "男性:b", "女性:c", "语言:中文"},
		"next":     {"group:Studio", "女性:a", "男性:b", "女性:c"},
		"artist":   {"ARTIST： Aki", "female:a", "男性:b", "女性:c"},
		"group":    {"社团:studio", "女性:a", "男性:b"},
		"tags":     {"female:a", "女性:a", "男性:b", "女性:c"},
		"partial":  {"女性:a", "男性:b", "男性:x"},
		"opposite": {"男性:a", "女性:b", "男性:c", "语言:中文"},
		"noise":    {"女性:a", "语言:中文"},
	} {
		if err := store.Replace(id(name), tags); err != nil {
			t.Fatal(err)
		}
	}
	if err := progress.Save(7, id("next"), 1); err != nil {
		t.Fatal(err)
	}
	visible := func(library string) bool { return library != second.ID }
	ctx := context.Background()
	check := func(want ...string) {
		t.Helper()
		items, err := store.Recommendations(ctx, lib, id("source"), 7, visible, 8)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, item := range items {
			if item.Completed != (item.ID == id("next")) {
				t.Errorf("wrong progress: %+v", item)
			}
			got = append(got, item.Source+"/"+item.Reason)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	check("exact.cbz/title", "next.cbz/title", "extra.cbz/title", "artist.cbz/creator", "group.cbz/creator", "writer.cbz/creator", "tags.cbz/tags", "partial.cbz/tags")
	items, err := store.Recommendations(ctx, lib, id("source"), 8, func(string) bool { return true }, 3)
	if err != nil || len(items) != 3 || items[2].ID != id("next") || items[2].Completed {
		t.Fatalf("cross-library: %+v %v", items, err)
	}
	if _, err = store.Recommendations(ctx, lib, id("星の航海"), 7, visible, 8); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("hidden source", err)
	}
	if items, err = store.Recommendations(ctx, lib, id("opposite"), 7, visible, 8); err != nil || len(items) != 0 {
		t.Fatalf("unrelated: %+v %v", items, err)
	}
	if err = store.Replace(id("tags"), nil); err != nil {
		t.Fatal(err)
	}
	if err = store.ApplyChanges(id("source"), TagChanges{Remove: []string{"团队:Studio"}}); err != nil {
		t.Fatal(err)
	}
	title, writer := "Unrelated", "Another writer"
	if _, err = lib.SetMetadata(id("writer"), MetadataEdit{Writer: &writer}); err != nil {
		t.Fatal(err)
	}
	if _, err = lib.SetMetadata(id("exact"), MetadataEdit{Title: &title}); err != nil {
		t.Fatal(err)
	}
	check("next.cbz/title", "extra.cbz/title", "artist.cbz/creator", "group.cbz/tags", "partial.cbz/tags")
	if err = os.Remove(filepath.Join(root, "next.cbz")); err != nil {
		t.Fatal(err)
	}
	fixture(t, root, "星の航海3.cbz")
	if _, err = lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	check("星の航海3.cbz/title", "extra.cbz/title", "artist.cbz/creator", "group.cbz/tags", "partial.cbz/tags")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = store.Recommendations(canceled, lib, id("source"), 7, visible, 8); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestRecommendationEditions(t *testing.T) {
	idx := &recommendationIndex{books: map[string]*indexedBook{}, postings: map[string][]*indexedBook{}}
	for _, in := range []recommendationInput{
		{id: "src", title: "[A] 星の航海 [123]", writer: "Aya"},
		{id: "reprint", title: "[A] 星の航海 [DL版]", writer: "Aya"},
		{id: "next", title: "[A] 星の航海 2", writer: "Aya"},
		{id: "edition", title: "星の航海２ [DL版]", writer: "Aya, Kai"},
		{id: "third", title: "星の航海 3", writer: "Aya"},
		{id: "fourth", title: "星の航海 4", writer: "Aya"},
		{id: "novel", title: "月面旅行", writer: "Aya"},
	} {
		if err := idx.publish(context.Background(), []*indexedBook{indexRecommendation(in, nil)}, nil, false); err != nil {
			t.Fatal(err)
		}
	}
	idx.editions = editionLinks{}
	idx.editions.connect(idx.books["src"], idx.books["reprint"])
	idx.editions.connect(idx.books["edition"], idx.books["next"])
	rank := func(limit int) []string {
		t.Helper()
		results, err := idx.rank(context.Background(), "src", func(string) bool { return true }, limit)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, item := range results {
			ids = append(ids, item.id)
		}
		return ids
	}
	if got := rank(8); !slices.Equal(got, []string{"edition", "third", "fourth", "novel"}) {
		t.Fatalf("separate volumes, one edition each: %v", got)
	}
	if got := rank(2); !slices.Equal(got, []string{"edition", "third"}) {
		t.Fatalf("best two works: %v", got)
	}
	if err := idx.publish(context.Background(), []*indexedBook{indexRecommendation(recommendationInput{id: "novel", title: "星の航海", number: "8", writer: "Aya"}, nil)}, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := rank(8); !slices.Contains(got, "novel") {
		t.Fatal("different metadata volume suppressed", got)
	}
}

// Exercise the same single-connection store as the server: rebuilding the
// tag index while a transaction waits on it must not deadlock readers.
func TestRecommendationConcurrentRefresh(t *testing.T) {
	store, err := OpenTags(filepath.Join(t.TempDir(), "books.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err = reader.New(store.db); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	fixture(t, root, "Forest.cbz")
	fixture(t, root, "Moon.cbz")
	lib, err := Load(root, store.db)
	if err != nil {
		t.Fatal(err)
	}
	books := lib.List()
	source, other := books[0].ID, books[1].ID
	tags := []string{"女性:a", "男性:b"}
	if err := store.Replace(source, tags); err != nil {
		t.Fatal(err)
	}
	query := func() int {
		items, err := store.Recommendations(context.Background(), lib, source, 1, func(string) bool { return true }, 8)
		if err != nil || len(items) > 1 || len(items) == 1 && (items[0].ID != other || items[0].Reason != "tags") {
			t.Errorf("unexpected recommendations %v, %v", items, err)
		}
		return len(items)
	}
	if query() != 0 {
		t.Fatal("unexpected initial match")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				query()
			}
		}()
	}
	for i := range 10 {
		if err := store.Replace(other, tags[:1+i%2]); err != nil {
			t.Fatal(err)
		}
		if query() != i%2 {
			t.Fatal("stale recommendations after tag edit")
		}
	}
	wg.Wait()
}
