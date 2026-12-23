package catalog

import (
	"context"
	"fmt"
	"slices"
	"strings"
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
		{"星降る夜の観測の話", "星降る夜の観測の話 春の章", true},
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

func TestWorkLocalTitleShortSeries(t *testing.T) {
	var books []*indexedBook
	for i, title := range []string{
		"星空観測記", "星空観測記 4.5 冬の星", "星空観測記 4 秋の星", "星空観測記 10 遠い空",
		"星空観測記 総集編+3+4+4.5+番外", "星空観測記総集編+3+4+4.5+番外 [DL版]",
		"星空観測記　夏の旅", "星空観測記 -個人合集-", "星空観測記 4 秋の星 (試)",
	} {
		library := "volumes"
		if i == 0 {
			library = "main"
		}
		books = append(books, indexRecommendation(recommendationInput{id: fmt.Sprint(i), title: title, library: library, writer: "Sky"}, nil))
	}
	all := func(string) bool { return true }
	idx := publishTitles(t, books...)
	for _, b := range books {
		f := idx.family(b.workID, all)
		if len(f.books) != len(books) || f.id != books[0].workID {
			t.Fatalf("from %q: %d files, want all under the standalone name", b.title, len(f.books))
		}
	}
	f := idx.family(books[0].workID, all)
	if !slices.Equal(f.books[len(books)-4:], []*indexedBook{books[2], books[8], books[1], books[3]}) {
		t.Fatal("want volumes 4, 4, 4.5, 10 after unnumbered titles")
	}
	recs, err := idx.rank(context.Background(), books[2].id, all, 2)
	if err != nil || len(recs) != 2 || recs[0].reason != "series" || recs[0].collectionID != f.id {
		t.Fatalf("missing series recommendation: %+v %v", recs, err)
	}
	volumes := func(lib string) bool { return lib == "volumes" }
	if got := idx.family(books[1].workID, volumes); len(got.books) != 1 {
		t.Fatal("a hidden main title linked unrelated subtitles")
	}
	renamed := indexRecommendation(recommendationInput{id: "0", title: "別の本", writer: "Sky"}, nil)
	if err := idx.publish(context.Background(), []*indexedBook{renamed}, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := idx.family(books[1].workID, all); len(got.books) != 1 {
		t.Fatal("a renamed main title still links the subtitles")
	}
}

func TestWorkLocalTitleShortGuard(t *testing.T) {
	for _, tc := range []struct{ root, other string }{
		{"星空観測記 春の旅", "星空観測記 夏の旅"},
		{"星空観測記", "星空観測記録 夏の旅"},
		{"星空観測記", "星空観測誌 夏の旅"},
		{"星空観測記", "別作品 星空観測記"},
		{"星空観測", "星空観測 夏の旅"},
		{"空空空空空", "空空空空空 夏の旅"},
		{"12345星空観測記", "12345星空観測記 春"},
		{"リクエスト", "リクエスト 春の旅"},
		{"星空観測記", "星空観測記念総集編+3+4"},
		{"Northern Lights Tokyo", "Northern Lights Compilationist Paris"},
		{"Northern Lights Tokyo", "Northern Lights Paris"},
		{"Observatorium Tokyo", "Observatorium  Compilation"},
		{"星空観測記4 北の星", "星空観測記5 南の星"},
		{"星空観測記Vol4 北の星", "星空観測記 南の星"},
	} {
		a := indexRecommendation(recommendationInput{id: "a", title: tc.root, writer: "Sky"}, nil)
		b := indexRecommendation(recommendationInput{id: "b", title: tc.other, writer: "Sky"}, nil)
		if idx := publishTitles(t, a, b); len(idx.links) > 0 {
			t.Errorf("unsafe short name %q / %q", tc.root, tc.other)
		}
	}
	base := indexRecommendation(recommendationInput{id: "a", title: "星空観測記", writer: "Other"}, nil)
	disabled := indexRecommendation(recommendationInput{id: "b", title: "星空観測記", writer: "Sky", excludeWork: true}, nil)
	a := indexRecommendation(recommendationInput{id: "c", title: "星空観測記 春の旅", writer: "Sky"}, nil)
	b := indexRecommendation(recommendationInput{id: "d", title: "星空観測記 夏の旅", writer: "Sky"}, nil)
	if idx := publishTitles(t, base, disabled, a, b); len(idx.links) > 0 {
		t.Fatal("different creator or excluded library supplied the main title")
	}
}

func TestWorkLocalTitleReleaseMarkers(t *testing.T) {
	for _, tt := range []struct{ a, b string }{
		{"星空観測記", "PIXIV FANBOX 星空観測記"},
		{"星空観測記", "星空観測記総集編+3+4+番外"},
		{"星空観測記", "星空観測記第4巻 春の旅"},
		{"星空観測記", "星空観測記Vol4 春の旅"},
		{"星空観測記Vol4 北の星", "星空観測記Vol5 南の星"},
		{"スターラインVol.4 北の星", "スターラインVol.5 南の星"},
		{"星空観測記 2.5話 北の星", "星空観測記 25話 南の星"},
		{"Sky Stories Vol.02 North", "Sky Stories Vol.03 South"},
		{"Northern Lights", "Northern Lights Compilation"},
		{"Northern Lights Summer Journey", "Northern Lights Compilation Winter Edition"},
	} {
		a := indexRecommendation(recommendationInput{id: "a", title: tt.a, writer: "Sky"}, nil)
		b := indexRecommendation(recommendationInput{id: "b", title: tt.b, writer: "Sky"}, nil)
		idx := publishTitles(t, a, b)
		if f := idx.family(a.workID, func(string) bool { return true }); len(f.books) != 2 {
			t.Errorf("release marker split %q and %q", tt.a, tt.b)
		}
	}
}

func TestWorkLocalTitleOmnibusScope(t *testing.T) {
	var books []*indexedBook
	for i, title := range []string{"Northern Lights Compilation", "Northern Lights Tokyo", "Northern Lights Paris", "Northern Lights"} {
		books = append(books, indexRecommendation(recommendationInput{id: fmt.Sprint(i), library: fmt.Sprint(i), title: title, writer: "Sky"}, nil))
	}
	idx := publishTitles(t, books...)
	if f := idx.family(books[0].workID, func(string) bool { return true }); len(f.books) != 4 {
		t.Fatalf("missing volumes with an explicit series name: %d", len(f.books))
	}
	if f := idx.family(books[1].workID, func(lib string) bool { return lib != "0" }); len(f.books) != 1 {
		t.Fatal("a hidden compilation supplied the phrase boundary")
	}
}

func TestWorkLocalTitleVisibleWitnesses(t *testing.T) {
	var books []*indexedBook
	for i, title := range []string{"星空観測記", "星空観測記 冬の旅", "星空観測記", "星空観測記 夏の旅", "星空観測記 春の旅"} {
		books = append(books, indexRecommendation(recommendationInput{
			id: fmt.Sprint(i), library: []string{"A", "A", "B", "C", "C"}[i], title: title, writer: "Sky",
		}, nil))
	}
	idx := publishTitles(t, books...)
	for _, tc := range []struct {
		libraries string
		want      int
	}{{"AC", 4}, {"BC", 3}, {"ABC", 5}, {"C", 1}} {
		f := idx.family(books[3].workID, func(lib string) bool { return strings.Contains(tc.libraries, lib) })
		if len(f.books) != tc.want {
			t.Errorf("access %s returned %d books, want %d", tc.libraries, len(f.books), tc.want)
		}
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
		indexRecommendation(recommendationInput{id: "roman", title: "COSMOS -冬の夜空- I-III", writer: "Sky", pages: 144}, nil),
		indexRecommendation(recommendationInput{id: "episode", title: "北の夜空の観測日記 第三話 冬(33)", writer: "Sky", pages: 48}, nil),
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
		for _, name := range []string{"新刊のお知らせまとめ", "新刊のお知らせまとめ 春", "新刊のお知らせまとめ 秋", "新刊のお知らせまとめ2 予約受付中", "新刊のお知らせまとめ2《予約受付中》"} {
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

func TestWorkReleaseNamesGuard(t *testing.T) {
	for _, title := range []string{"[Fanbox] Star Sky [12345]", "Star Sky (12345678)", "Night-Shift 2", "[Night Shift] Night Shift", "Pixiv FANBOX", "[Sky] リクエスト 1"} {
		b := indexRecommendation(recommendationInput{id: "bad", title: title}, []string{"艺术家:Star Sky", "团队:Night Shift"})
		if b.workName != "" || b.stem != "" {
			t.Errorf("accepted credit or placeholder %q", title)
		}
	}
}

func TestWorkProfileArchive(t *testing.T) {
	for _, title := range []string{"[Pixiv] Star Sky - S.S. (660275) [1234567]", "[PIXIV] 星空 (12345678) 2025.12.03", "[Pixiv] 星空 (12345678)", "[Pixiv] 星空 (12345678).1", "[Artist] SkyP2 [1234567]"} {
		b := indexRecommendation(recommendationInput{id: "p", title: title}, nil)
		if b.stem != "" || b.workID != "" {
			t.Errorf("profile treated as a publication: %s", title)
		}
	}
	for _, title := range []string{"[Pixiv] 星空 (2025)", "[Pixiv] 星空 (12345678) 月の旅", "星空 (12345678)", "[Artist] SkyP2 月の旅"} {
		if indexRecommendation(recommendationInput{id: "n", title: title}, nil).stem == "" {
			t.Errorf("lost an independently named title: %s", title)
		}
	}
}

func TestWorkFolderCopies(t *testing.T) {
	for _, tc := range []struct {
		series, name string
		keep         bool
	}{
		{"[Sky]", "Sky.1", false}, {"[Sky]", "Sky.2", false},
		{"[Sky]", "Star.1", true}, {"[Sky]", "Sky 1", true}, {"Sky", "Sky.1", true},
	} {
		book := Book{ID: "copy", Series: tc.series}
		book.Title = tc.name
		got := indexRecommendation(recommendationFields(&book), nil)
		if (got.stem != "") != tc.keep {
			t.Errorf("series %q title %q produced %q", tc.series, tc.name, got.stem)
		}
	}
}

func TestWorkBilingualHeading(t *testing.T) {
	main := indexRecommendation(recommendationInput{id: "main", title: "青空学園放送部の物語", writer: "Sky"}, nil)
	a := indexRecommendation(recommendationInput{id: "a", title: "青空学園放送部の物語｜星空之旅1~4", writer: "Sky"}, nil)
	b := indexRecommendation(recommendationInput{id: "b", title: "青空学園放送部の物語｜星空之旅1~4", writer: "Sky"}, nil)
	idx := publishTitles(t, main, a, b)
	for _, book := range []*indexedBook{a, main} {
		f := idx.family(book.workID, func(string) bool { return true })
		if len(f.books) != 3 || f.id != main.workID {
			t.Errorf("standalone title lost to a bilingual omnibus")
		}
	}
}

func TestWorkBranchNames(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"X3planet", "X3planet@Moon2", true},
		{"X3planet@Sky", "X3planet@Moon2", false},
		{"Wandering Star", "Wandering Star EXTRA", true},
		{"Wandering Star", "Wandering Star Trek", false},
		{"青空学園放送部の物語〜夏編", "青●学園放送部の物語｜星空之旅1~4", true},
		{"青空学園放送部の物語〜夏編", "青海学園放送部の物語", false},
		{"青空学園放送部の物語〜夏編", "青空学園放送部の物語5流星編", true},
		{"星野空の春期観察日記", "星野空の特別観察日記", true},
		{"星野空の春期観察日記", "星野空の冬の日記", false},
	} {
		tags := []string{"艺术家:Sky", "角色:星野空", "原作:星物語"}
		a := indexRecommendation(recommendationInput{id: "a", title: tc.a}, tags)
		b := indexRecommendation(recommendationInput{id: "b", title: tc.b}, tags)
		idx := publishTitles(t, a, b)
		if got := len(idx.family(a.workID, func(string) bool { return true }).books) == 2; got != tc.want {
			t.Errorf("%s / %s joined=%t", tc.a, tc.b, got)
		}
	}
}
func TestWorkCrossScriptRun(t *testing.T) {
	for _, tc := range []struct {
		last  string
		split bool
		want  int
	}{
		{"月と星空4 [700017]", false, 4}, {"月と星空4 [711122]", false, 2}, {"月と星空4 [700017]", true, 2}, {"月と星空5 [700017]", false, 2},
	} {
		var books []*indexedBook
		for i, title := range []string{"Tsuki to Hoshizora [700001]", "Tsuki to Hoshizora 2 [700003]", "月と星空3 [700011]", tc.last} {
			lib := "A"
			if tc.split && i == 3 {
				lib = "B"
			}
			books = append(books, indexRecommendation(recommendationInput{id: fmt.Sprint(i), library: lib, title: title}, []string{"艺术家:Sky", "其他:系列作品"}))
		}
		idx := publishTitles(t, books...)
		if got := len(idx.family(books[0].workID, func(string) bool { return true }).books); got != tc.want {
			t.Errorf("%+v got %d", tc, got)
		}
	}
}

func TestWorkSplitChapter(t *testing.T) {
	var books []*indexedBook
	for i, title := range []string{"星空観測日記の旅 第4話", "星空観測日記の旅 第7話／前編", "星空観測日記の旅 第7話／後編"} {
		books = append(books, indexRecommendation(recommendationInput{id: fmt.Sprint(i), writer: "Sky", title: title}, nil))
	}
	idx := publishTitles(t, books...)
	if n := len(idx.family(books[0].workID, func(string) bool { return true }).books); n != 3 {
		t.Errorf("found %d chapters", n)
	}
}

func TestPairedPartsShortHeading(t *testing.T) {
	var books []*indexedBook
	for i, name := range []string{"星降る港の旅 前編", "星降る港の旅 後編", "星降る港の旅 冬", "星降る港の旅 後編"} {
		writer := "Sky"
		if i == 3 {
			writer = "Other"
		}
		books = append(books, indexRecommendation(recommendationInput{id: fmt.Sprint(i), library: "A", writer: writer, title: "[Circle (" + writer + ")] " + name + " [中国翻訳] [123456]"}, nil))
	}
	idx := publishTitles(t, books...)
	f := idx.family(books[0].workID, func(string) bool { return true })
	if len(f.books) != 2 || f.books[0].id != "0" || f.books[1].id != "1" {
		t.Fatalf("unexpected pair %+v", f.books)
	}
	if view := visibleWork(f, func(string) bool { return true }, 0, 2, false); view.name != "星降る港の旅" {
		t.Fatalf("collection named after one part: %q", view.name)
	}
}
