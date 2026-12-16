package catalog

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
)

// Use the real background publication path with cached, unrelated pages.
func publishTitles(t *testing.T, books ...*indexedBook) *recommendationIndex {
	t.Helper()
	s := new(Tags)
	idx := &s.recommendations
	ctx := context.Background()
	if err := idx.publish(ctx, books, nil, true); err != nil {
		t.Fatal(err)
	}
	rev, groups, candidates := idx.workCandidates()
	pass := workCache{heads: map[string]*workPrint{}, windows: editionSamples{}}
	for id := range candidates {
		pass.heads[id] = new(workPrint)
	}
	if err := s.matchAliases(ctx, rev, groups, candidates, &pass, map[workWindow]bool{}, windowReader{}, new(atomic.Int64)); err != nil {
		t.Fatal(err)
	}
	return idx
}

func TestWorkLocalTitleSeries(t *testing.T) {
	var books []*indexedBook
	for i, name := range []string{
		"３年星組の天体観測日記complete", "２年星組の天体観測日記　雨のあとに見えた流れ星の秘密", "1年星組の天体観測日記",
		"3年星組の天体観測日記", "1年星組の天体観測日記 [DL版]", "2年星組の天体観測日記 雨のあとに見えた流れ星の秘密 [DL版]",
	} {
		b := indexRecommendation(recommendationInput{id: fmt.Sprint(i), library: []string{"A", "B", "C"}[i%3], title: "(C100) [Circle (Sky)] " + name + " [翻訳]"}, []string{"团队:Circle", "作者:Sky"})
		books = append(books, b)
	}
	all := func(string) bool { return true }
	idx := publishTitles(t, books...)
	f := idx.family(books[2].workID, all)
	if len(f.books) != 6 {
		t.Fatalf("found %d files, want all six", len(f.books))
	}
	for i, b := range f.books {
		if b.key[0] != byte('1'+i/2) {
			t.Fatalf("wrong volume order at %d: %s", i, b.key)
		}
	}
	if v := visibleWork(f, all, 0, 10, false); v.count != 6 {
		t.Fatalf("title alone collapsed editions: %+v", v)
	}
	items, err := idx.rank(context.Background(), "1", all, 5)
	if err != nil || len(items) != 5 || slices.ContainsFunc(items, func(r relatedBook) bool { return r.reason != "series" || r.collectionID != f.id }) {
		t.Fatalf("series ranking %+v: %v", items, err)
	}
	noA := func(lib string) bool { return lib != "A" }
	if v := visibleWork(idx.family(books[1].workID, noA), noA, 0, 10, true); v.count != 4 {
		t.Fatalf("lost direct visible evidence: %+v", v)
	}
	if err := idx.publish(context.Background(), []*indexedBook{indexRecommendation(recommendationInput{id: "0", title: "another story", writer: "Sky"}, nil)}, nil, false); err != nil {
		t.Fatal(err)
	}
	if len(idx.family(books[0].workID, all).books) > 1 {
		t.Fatal("stale edge survived rename")
	}
}

func TestWorkLocalTitleBoundaries(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"1年星組の天体観測日記", "2年星組の天体観測日記 雨のあとに見えた流れ星の秘密", true},
		{"Orbit Beyond the Mountains", "Orbit Beyond the Mountains 2 - First Snow", true},
		{"星降る夜の観測日記 春の章", "星降る夜の観測日記 夏の章", true},
		{"トラップトリップ", "トラップトリップ 後編", true},
		{"星降る夜の観測日記1 冬の章", "星降る夜の観測日記2 春の章", true},
		{"青空短編complete", "青空短編complete 別の本", false},
		{"月夜の散歩道と星の記録", "月夜の散歩道と星の記録：続く旅", true},
		{"An Ordinary Morning in Tokyo", "An Ordinary Morning in Paris", false},
		{"明日へ 春", "明日へ 夏", false},
		{"11月新刊お知らせまとめ", "12月新刊お知らせまとめ", false},
		{"2024年星組の観測日記", "2025年星組の観測日記", false},
		{"別作品 星降る夜の観測日記", "星降る夜の観測日記", false},
		{"3月のライオン 特別版", "4月のライオン 特別版", false},
		{"1年星組の天体観測日記", "2年星組の天体観測日誌", false},
		{"qtr-redownload-4a499581-d314-4c84-a1ed-8787d1974044", "qtr-redownload-8a1330cd-12cd-44bd-87d1-5bfc1b5de99b", false},
		{"Gallery 202508 - 202609 北の星座図鑑 春", "Gallery 202508 - 202609 北の星座図鑑 冬", false},
		{"風の星complete", "風の星 空の章", false},
		{"空空空空空空空空 青の章", "空空空空空空空空 夏の章", false},
	} {
		t.Run(tc.a, func(t *testing.T) {
			a := indexRecommendation(recommendationInput{id: "a", title: "[Studio (Sky)] " + tc.a}, nil)
			b := indexRecommendation(recommendationInput{id: "b", title: tc.b, writer: "Sky"}, nil)
			idx := publishTitles(t, a, b)
			if got := len(idx.family(a.workID, func(string) bool { return true }).books) == 2; got != tc.want {
				t.Errorf("%q / %q matched=%t", tc.a, tc.b, got)
			}
		})
	}
}

func TestWorkLocalTitleVolumeOrder(t *testing.T) {
	var books []*indexedBook
	for i, name := range []string{"星降る夜の観測日記10 冬の章", "星降る夜の観測日記 第2巻", "星降る夜の観測日記1 春の章"} {
		books = append(books, indexRecommendation(recommendationInput{id: fmt.Sprint(i), title: name, writer: "Sky"}, nil))
	}
	idx := publishTitles(t, books...)
	group := idx.family(books[0].workID, func(string) bool { return true })
	if !slices.Equal(group.books, []*indexedBook{books[2], books[1], books[0]}) {
		t.Fatal("subtitle volume hints must sort with explicit volumes")
	}
}

func TestWorkLocalTitleDoesNotProbeUnrelatedCompilations(t *testing.T) {
	books := []*indexedBook{
		indexRecommendation(recommendationInput{id: "compilation", title: "North Sea 1-3", writer: "Sky", pages: 144}, nil),
		indexRecommendation(recommendationInput{id: "year", title: "3年星組の天体観測日記", writer: "Sky", pages: 40}, nil),
		indexRecommendation(recommendationInput{id: "chapter", title: "星降る夜の観測日記3 冬の章", writer: "Sky", pages: 60}, nil),
		indexRecommendation(recommendationInput{id: "volume", title: "北の海 3", writer: "Sky", pages: 48}, nil),
	}
	compilation, volume := books[0], books[3]
	_, windows := titleEvidence(context.Background(), map[string][]*indexedBook{"artist:sky": books})
	if len(windows) != 1 || !slices.Equal(windows[workWindow{compilation, 97}], []*indexedBook{volume}) {
		t.Fatalf("sort hints caused %d windows, want only the explicitly numbered volume", len(windows))
	}
}

func TestWorkLocalTitleFrequency(t *testing.T) {
	var books []*indexedBook
	for _, author := range []string{"A", "B", "C", "D", "E"} {
		for _, name := range []string{"新刊のお知らせまとめ 春", "新刊のお知らせまとめ 秋"} {
			books = append(books, indexRecommendation(recommendationInput{id: fmt.Sprint(len(books)), title: name, writer: author}, nil))
		}
	}
	idx := publishTitles(t, books...)
	if len(idx.links) != 0 {
		t.Fatalf("shared release boilerplate linked %d works", len(idx.links))
	}
}

func TestWorkLocalTitleScope(t *testing.T) {
	makeBook := func(id, name, author string, exclude bool) *indexedBook {
		return indexRecommendation(recommendationInput{id: id, library: id, title: name, writer: author, excludeWork: exclude}, []string{"团队:team"})
	}
	a := makeBook("a", "星降る夜の観測日記", "Sky", false)
	b := makeBook("b", "星降る夜の観測日記 北の天文台の物語", "Sky", false)
	c := makeBook("c", "星降る夜の観測日記 北の天文台の物語 冬の巻", "Sky", false)
	other := makeBook("d", "星降る夜の観測日記 夏の章", "Other", false)
	disabled := makeBook("e", "星降る夜の観測日記 秋の章", "Sky", true)
	idx := publishTitles(t, a, b, c, other, disabled)
	all := func(string) bool { return true }
	for _, book := range []*indexedBook{a, b, c, other} {
		f := idx.family(book.workID, all)
		if len(f.books) > 2 || slices.Contains(f.books, disabled) || book == other && len(f.books) > 1 {
			t.Fatalf("unsafe transitive links for %s: %+v", book.id, f.keys)
		}
	}
	if len(idx.family(b.workID, all).books) != 2 {
		t.Fatal("most specific common title lost")
	}
}

func TestRecommendationLocalTitle(t *testing.T) {
	a := indexRecommendation(recommendationInput{id: "a", title: "1年星組の天体観測日記", writer: "Sky"}, nil)
	b := indexRecommendation(recommendationInput{id: "b", title: "2年星組の天体観測日記 雨のあとに見えた流れ星の秘密", writer: "Sky", excludeWork: true}, nil)
	idx := publishTitles(t, a, b)
	got, err := idx.rank(context.Background(), "a", func(string) bool { return true }, 1)
	if err != nil || len(got) != 1 || got[0].reason != "title" {
		t.Fatalf("local title should rank without auto collections: %+v %v", got, err)
	}
}

func TestRecommendationSubtitleSpelling(t *testing.T) {
	a := indexRecommendation(recommendationInput{id: "a", title: "北の天文台から見た星空の観測日記", writer: "Sky"}, nil)
	b := indexRecommendation(recommendationInput{id: "b", title: "北の天文台から見た星空の観察日記 冬の夜に見えた流れ星の秘密", writer: "Sky"}, nil)
	idx := publishTitles(t, a, b)
	for _, id := range []string{"a", "b"} {
		items, err := idx.rank(context.Background(), id, func(string) bool { return true }, 1)
		if err != nil || len(items) != 1 || items[0].reason != "title" {
			t.Fatalf("one substitution deserves a recommendation only, got %+v %v", items, err)
		}
	}
}

func TestWorkLocalTitleScale(t *testing.T) {
	books := map[string]*indexedBook{}
	for i := range 3000 {
		id := fmt.Sprintf("%04d", i)
		books[id] = indexRecommendation(recommendationInput{id: id, library: "A", title: "星降る夜の観測日記 おまけ" + id + "の巻", writer: "Sky"}, nil)
	}
	links, stats := localTitleEvidence(context.Background(), books)
	if stats.groups != 1 || len(links) != len(books)-1 {
		t.Fatalf("expected a single sparse family, got %+v", stats)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if links, _ := localTitleEvidence(ctx, books); len(links) != 0 {
		t.Fatal("cancelled matcher published links")
	}
}
