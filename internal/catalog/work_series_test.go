package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
)

func TestWorkSeriesManualPriority(t *testing.T) {
	s, lib, _, a, b := recommendationFixture(t)
	ctx := context.Background()
	all := func(string) bool { return true }
	series := []ManualSeries{{ID: "m2", Books: []string{a, "deleted", b}}, {ID: "m1", Books: []string{b, a}}}
	s.SetManualSeries(series)
	series[0].Books[2] = "gone"
	got, err := s.Recommendations(ctx, lib, a, 1, all, 8)
	if err != nil || len(got) != 1 || got[0].ID != b || got[0].CollectionID != "m2" || got[0].Reason != "series" {
		t.Fatalf("expected first saved series once, got %+v, %v", got, err)
	}
	s.SetManualSeries(nil)
	if got, err = s.Recommendations(ctx, lib, a, 1, all, 8); err != nil || len(got) != 0 {
		t.Fatalf("stale manual series: %+v, %v", got, err)
	}
}

func TestWorkSeriesRecommendationsUseVisibleEditions(t *testing.T) {
	ctx := context.Background()
	var s Tags
	var books []*indexedBook
	for _, sample := range []recommendationInput{
		{id: "src", title: "Travel 3"},
		{id: "a", title: "Travel 2", library: "hidden", bytes: 300},
		{id: "b", title: "Travel 2"},
		{id: "c", title: "Travel 02 [DL版]", bytes: 200},
		{id: "d", title: "Travel 4"},
		{id: "other", title: "Elsewhere"},
	} {
		books = append(books, indexRecommendation(sample, nil))
	}
	if err := s.recommendations.publish(ctx, books, nil, true); err != nil {
		t.Fatal(err)
	}
	links := editionLinks{}
	for _, pair := range [][2]int{{1, 2}, {1, 3}, {2, 3}} {
		links.connect(books[pair[0]], books[pair[1]])
	}
	s.recommendations.editions = links
	visible := func(id string) bool { return id != "hidden" }
	page, ids, err := s.recommendations.editionPage("b", visible, 0, 24)
	if err != nil || page.Total != 2 || page.Representative != "c" || page.CollectionID == "" || !slices.Equal(ids, []string{"c", "b"}) {
		t.Fatalf("visible editions: %+v %v %v", page, ids, err)
	}
	page, ids, err = s.recommendations.editionPage("b", func(string) bool { return true }, 1, 1)
	if err != nil || page.Total != 3 || page.Representative != "a" || len(ids) != 1 || ids[0] == "a" {
		t.Fatalf("edition pagination: %+v %v %v", page, ids, err)
	}
	s.SetManualSeries([]ManualSeries{{ID: "m1", Books: []string{"src", "other", "d"}}})
	got, err := s.recommendations.rank(ctx, "src", func(id string) bool { return id != "hidden" }, 8)
	if err != nil || len(got) != 3 || got[0].id != "other" || got[1].id != "d" || got[1].collectionID != "m1" || got[2].id != "c" {
		t.Fatalf("expected manual picks then the largest visible edition of volume 2, got %+v, %v", got, err)
	}
}

func TestWorkSeriesEvidence(t *testing.T) {
	for _, sample := range []struct {
		name          string
		first, second recommendationInput
		want          bool
	}{
		{"no metadata", recommendationInput{title: "Star Voyage"}, recommendationInput{title: "Star Voyage vol. ２"}, true},
		{"publisher", recommendationInput{title: "(C99) [Studio (A)] 青空 [汉化] [123456]"}, recommendationInput{title: "(C102) [Studio (A)] 青空第２卷 [DL版]"}, true},
		{"mixed credits", recommendationInput{title: "[Studio (A)] 星の海"}, recommendationInput{title: "星の海 第2巻", writer: "A"}, true},
		{"bracketed volumes", recommendationInput{title: "星の海 [第1卷] [12345]"}, recommendationInput{title: "星の海 [第2卷] [56789]"}, true},
		{"metadata volumes", recommendationInput{title: "星の海", writer: "A", number: "2.50"}, recommendationInput{title: "星の海", writer: "a", number: "10"}, true},
		{"unverified reprint", recommendationInput{title: "星の海01 [DL版]"}, recommendationInput{title: "星の海 第1卷 [翻訳]"}, true},
		{"decimal reprint", recommendationInput{title: "星の海", writer: "A", number: "02.50"}, recommendationInput{title: "星の海", writer: "A", number: "2.5"}, true},
		{"other author", recommendationInput{title: "星の海", writer: "A"}, recommendationInput{title: "星の海2", writer: "B"}, false},
		{"other prefix", recommendationInput{title: "[Studio (A)] 星の海"}, recommendationInput{title: "[Studio (B)] 星の海2"}, false},
		{"same creator only", recommendationInput{title: "星の海1", writer: "A"}, recommendationInput{title: "星の湖2", writer: "A"}, false},
		{"bare number", recommendationInput{title: "第01卷", writer: "A"}, recommendationInput{title: "第02卷", writer: "A"}, false},
		{"long file ids", recommendationInput{title: "Work 1234567"}, recommendationInput{title: "Work 1234568"}, false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			sample.first.id, sample.second.id = "a", "b"
			idx := &recommendationIndex{}
			ctx := context.Background()
			if err := idx.publish(ctx, []*indexedBook{indexRecommendation(sample.first, nil), indexRecommendation(sample.second, nil)}, nil, true); err != nil {
				t.Fatal(err)
			}
			got, err := idx.rank(ctx, "a", func(string) bool { return true }, 1)
			if err != nil || (len(got) == 1 && got[0].reason == "series") != sample.want {
				t.Fatalf("series = %v, got %+v, %v", sample.want, got, err)
			}
		})
	}
}

func TestWorkSeriesSpecialVolumeOrder(t *testing.T) {
	var previous *indexedBook
	for _, title := range []string{"Orbit 1", "Orbit 【1-6】 [DL版]", "Orbit 1～11", "Orbit 1.1", "Orbit Vol. 2", "Orbit 第4.5卷", "Orbit 6", "Orbit 16", "Orbit 45"} {
		book := indexRecommendation(recommendationInput{title: title, writer: "A"}, nil)
		if book.workName != "Orbit" || previous != nil && (book.workID != previous.workID || book.workOrder <= previous.workOrder) {
			t.Fatalf("out of order: %q grouped under %q with key %q", title, book.workName, book.workOrder)
		}
		previous = book
	}
	for _, pair := range [][2]string{{"Orbit 4.5", "Orbit 45"}, {"Orbit 1-6", "Orbit 16"}} {
		a := indexRecommendation(recommendationInput{title: pair[0], writer: "A"}, nil)
		b := indexRecommendation(recommendationInput{title: pair[1], writer: "A"}, nil)
		if a.workOrder == b.workOrder {
			t.Fatalf("merged two different volumes: %v", pair)
		}
	}
}

func TestWorkSeriesIncrementalChanges(t *testing.T) {
	s, lib, root, a, b := recommendationFixture(t)
	ctx := context.Background()
	all := func(string) bool { return true }
	for i := 0; i < 24; i++ {
		for vol := 1; vol <= 2; vol++ {
			workFixture(t, root, fmt.Sprintf("Story %c Vol. %d.cbz", 'A'+i, vol))
		}
	}
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	for id, title := range map[string]string{a: "Winter 1", b: "Winter 2"} {
		if _, err := lib.PatchMetadata(id, map[string]*string{"title": &title}); err != nil {
			t.Fatal(err)
		}
	}
	page := func(total int) string {
		t.Helper()
		items, n, err := s.WorkSeriesPage(ctx, lib, all, CollectionFilter{}, 24, 24)
		if n != total || err != nil || len(items) != total-24 {
			t.Fatalf("last page: %+v, %d, %v", items, n, err)
		}
		if len(items) == 0 {
			return ""
		}
		return items[0].ID
	}
	id := page(25)
	if err := s.Replace(b, []string{"artist:A"}); err != nil {
		t.Fatal(err)
	}
	page(24)
	if _, _, err := s.WorkSeriesMembers(ctx, lib, id, 1, all, 0, 24, false); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("old collection still visible", err)
	}
	if err := s.Replace(a, []string{"艺术家:A"}); err != nil {
		t.Fatal(err)
	}
	next := page(25)
	if next == id {
		t.Fatal("different credited creators share an id")
	}
	if err := s.Replace(a, []string{"艺术家:A", "女性:X"}); err != nil {
		t.Fatal(err)
	}
	if page(25) != next {
		t.Fatal("unrelated tag changed collection id")
	}
}

func TestWorkReleaseNames(t *testing.T) {
	for _, title := range []string{"Voyage 1-3全", "Voyage (オリジナル) 1+2 无修", "Voyage 1~5+會場限定本", "Voyage Soushuuhen 1-5", "Voyage 總集篇", "_ Voyage 2"} {
		b := indexRecommendation(recommendationInput{title: title}, nil)
		if b.workName != "Voyage" {
			t.Errorf("%s => %s", title, b.workName)
		}
	}
}

func TestWorkTranslatedReleaseNames(t *testing.T) {
	for _, tt := range []struct{ raw, want string }{
		{"星の海 2 (オリジナル) [翻訳] [DL版] x3200 [123456]", "星の海 2"},
		{"星の海 4 [中国翻訳] [無修正] 白杨汉化组 [archive]", "星の海 4"},
		{"星の海 3 [翻訳] 阿聰無修正化", "星の海 3"},
		{"星の海 5 - 星之海 5", "星の海 5"},
		{"A Voyage 5 - 星之海5 (decensored)", "A Voyage 5"},
		{"A Voyage Soushuuhen - 星之海 總集篇", "A Voyage"},
		{"Voyage 1 - 新标题2", "Voyage 1 - 新标题2"},
		{"Voyage 1 - Chapter 1", "Voyage 1 - Chapter 1"},
		{"Voyage X3200", "Voyage X3200"},
		{"星の海合集（无修正）", "星の海"},
		{"星の海 総集編2", "星の海 2"},
	} {
		got := indexRecommendation(recommendationInput{title: tt.raw}, nil)
		want := indexRecommendation(recommendationInput{title: tt.want}, nil)
		if got.workID != want.workID || got.workOrder != want.workOrder {
			t.Errorf("%s => %s (%s), want %s (%s)", tt.raw, got.workName, got.workOrder, want.workName, want.workOrder)
		}
	}
}

func TestWorkPeriodicalIssues(t *testing.T) {
	issue := func(title, writer string, pages int) *indexedBook {
		return indexRecommendation(recommendationInput{title: title, writer: writer, pages: pages}, nil)
	}
	early := issue("COMIC Sky 2025年2月号 [DL版]", "A", 302)
	late := issue("COMIC Sky 2025年11月号", "B", 370)
	if early.workID != late.workID || early.workName != "COMIC Sky" || compareVolume(early, late) >= 0 || early.creators[0] == late.creators[0] {
		t.Error("monthly issues need one title, chronological order and distinct credits")
	}
	if alt := issue("COMIC Sky 2025-02", "C", 303); alt.workID != early.workID || alt.workOrder != early.workOrder {
		t.Error("ISO issue month was interpreted as a volume range")
	}
	if issue("コミック 青空 08", "A", 600).workID != issue("コミック 青空 09", "B", 622).workID {
		t.Error("numbered issues split by contributor")
	}
	for _, name := range []string{"星の旅 12", "Comic Journey 1-6", "COMIC Sky 2025年15月号"} {
		if issue(name, "A", 600).workID == issue(name, "B", 600).workID {
			t.Errorf("ignored authors for %q", name)
		}
	}
	if issue("Comic Journey 1", "A", 40).workID == issue("Comic Journey 1", "B", 40).workID {
		t.Error("short titles should retain artist identity")
	}
}

func TestWorkAnonymousNames(t *testing.T) {
	ctx := context.Background()
	var idx recommendationIndex
	a := indexRecommendation(recommendationInput{id: "a", title: "自用 1"}, nil)
	other := indexRecommendation(recommendationInput{id: "other", title: "自用 2"}, nil)
	named := indexRecommendation(recommendationInput{id: "b", title: "Orbit (旅程) 2"}, nil)
	if a.workID == other.workID || a.workName != "" || named.workName != "Orbit (旅程)" {
		t.Fatalf("confusing title %q, %q", a.workName, named.workName)
	}
	if err := idx.publish(ctx, []*indexedBook{a, other, named}, nil, true); err != nil {
		t.Fatal(err)
	}
	idx.links = map[string][]workLink{a.workID: {{a, named}}, named.workID: {{named, a}}}
	for _, key := range []string{a.workID, named.workID} {
		f := idx.family(key, func(string) bool { return true })
		if len(f.books) != 2 || f.id != named.workID {
			t.Fatalf("anonymous volume should join by pages only: %+v", f)
		}
	}
}

func TestWorkShortNamesNeedPageEvidence(t *testing.T) {
	ctx := context.Background()
	var idx recommendationIndex
	a := indexRecommendation(recommendationInput{id: "a", title: "夏"}, nil)
	b := indexRecommendation(recommendationInput{id: "b", title: "夏"}, nil)
	c := indexRecommendation(recommendationInput{id: "c", title: "Summer"}, nil)
	if err := idx.publish(ctx, []*indexedBook{a, b, c}, nil, true); err != nil {
		t.Fatal(err)
	}
	_, groups, candidates := idx.workCandidates()
	if len(candidates) != 3 || a.workID == b.workID {
		t.Fatal("short names must remain independent page candidates")
	}
	p := &workPrint{{1}, {255, 255, 255, 255, 255, 255, 255, 255, 255}}
	idx.links, _ = matchGroups(ctx, groups, map[string]*workPrint{"a": p, "c": p}, nil, nil)
	f := idx.family(a.workID, func(string) bool { return true })
	if f.id != c.workID || len(f.books) != 2 || slices.Contains(f.books, b) {
		t.Fatal("only the copy with matching pages should join the named work")
	}
}

func TestWorkListAccessCache(t *testing.T) {
	ctx := context.Background()
	var store Tags
	lib := &Library{byID: map[string]int{}}
	idx := &store.recommendations
	idx.library = lib
	var books []*indexedBook
	for i, library := range []string{"open", "open", "private"} {
		id := fmt.Sprint(i)
		b := indexRecommendation(recommendationInput{id: id, library: library, title: "Voyage " + id}, []string{library})
		books = append(books, b)
		lib.byID[id] = i
		lib.books = append(lib.books, Book{ID: id, LibraryID: library})
	}
	if err := idx.publish(ctx, books, nil, true); err != nil {
		t.Fatal(err)
	}
	private := true
	read := func(id string) bool { return id == "open" || private }
	check := func(tag string, total, editions int) {
		t.Helper()
		items, n, err := store.WorkSeriesPage(ctx, lib, read, CollectionFilter{Tags: []string{tag}}, 0, 24)
		if err != nil || n != total || len(items) != total || n > 0 && items[0].Editions != editions {
			t.Fatalf("visibility %t: %+v %d %v", private, items, n, err)
		}
	}
	check("private", 1, 3)
	private = false
	check("private", 0, 0)
	check("open", 1, 2)
	private = true
	check("private", 1, 3)
	updated := indexRecommendation(books[2].recommendationInput, []string{"changed"})
	if err := idx.publish(ctx, []*indexedBook{updated}, nil, false); err != nil {
		t.Fatal(err)
	}
	check("private", 0, 0)
	check("changed", 1, 3)
	private = false
	check("changed", 0, 0)
}

func TestWorkListAfterWithdrawal(t *testing.T) {
	s, lib, _, a, b := recommendationFixture(t)
	ctx := context.Background()
	for _, id := range []string{a, b} {
		title := "Winter"
		if _, err := lib.PatchMetadata(id, map[string]*string{"title": &title}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(string) bool { return true }
	items, n, err := s.WorkSeriesPage(ctx, lib, read, CollectionFilter{}, 0, 24)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	remaining := lib.books[lib.byID[a]]
	lib.publishBooks([]Book{remaining}, map[string]int{a: 0}, false)
	if _, n, err = s.WorkSeriesPage(ctx, lib, read, CollectionFilter{}, 0, 24); err != nil || n != 0 {
		t.Fatal("cached after withdrawal", n, err)
	}
	if _, _, err = s.WorkSeriesMembers(ctx, lib, items[0].ID, 1, read, 0, 24, false); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("withdrawn edition in details", err)
	}
}
