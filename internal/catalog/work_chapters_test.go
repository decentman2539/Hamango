package catalog

import (
	"fmt"
	"slices"
	"testing"
)

func TestWorkChapters(t *testing.T) {
	for _, tt := range []struct {
		name   string
		titles []string
	}{
		{"星空観測日記", []string{"星空観測日記", "星空観測日記〜北の星空〜 前編", "星空観測日記〜北の星空〜 後編", "星空観測日記番外編 春の星", "星空観測日記番外編 冬の星"}},
		{"星降る夜の観測日記", []string{"星降る夜の観測日記", "星降る夜の観測日記Final", "星降る夜の観測日記2学期〜遠足編〜"}},
		{"星空", []string{"星空", "星空 -hoshizora- 〈第1話〉", "星空 -hoshizora- 第三話", "星空 -hoshizora- 最終話"}},
		{"星空観測", []string{"星空観測", "星空観測#1 北へ", "星空観測#4 西へ", "星空観測2 #1東へ", "星空観測2#2 冬"}},
		{"北の星空日記", []string{"北の星空日記。「空」", "北の星空日記。「雲」", "北の星空日記。「雨」"}},
		{"ホシゾラ日記", []string{"ホシゾラ日記・青 〜月の空〜", "ホシゾラ日記・赤 〜春の旅〜", "ホシゾラ日記・黒"}},
		{"星空観測日記", []string{"星空観測日記―COSMOS saga 2nd story ― I", "星空観測日記II －COSMOS saga 2nd story－", "星空観測日記III -COSMOS saga 2nd story- + 4Pリーフレット"}},
		{"星空観測日記", []string{"星空観測日記 -COSMOS saga 3rd story-", "星空観測日記 II -COSMOS saga 3rd story- + 特典折本", "星空観測日記III ―COSMOS saga 3rd story―"}},
		{"COSMOS", []string{"COSMOS -夜空の星-", "COSMOS―夜空の星― II", "COSMOS~夜空の星~ Ⅰ-Ⅱ", "Cosmos II - 特装版 カラー小冊子付き"}},
		{"WINTER MOON", []string{"WINTER MOON 〜冬の星空〜", "WINTER MOON 2nd period", "WINTER MOON 3rd period", "Winter Moon 4TH PERIOD"}},
		{"夜空の観測日記", []string{"夜空の観測日記", "夜空の観測日記 PART 2", "夜空の観測日記 PART 3"}},
		{"夜空の観測日記", []string{"夜空の観測日記", "夜空の観測日記 第2話 冬の日", "夜空の 観測日記 第3話 遠征"}},
		{"夜空の観測日記", []string{"夜空の観測日記", "夜空の観測日記！第二話 冬(33)"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var books []*indexedBook
			for i, title := range tt.titles {
				books = append(books, indexRecommendation(recommendationInput{id: fmt.Sprint(i), writer: "Sky", title: title}, []string{"其他:系列作品"}))
			}
			wrong := indexRecommendation(recommendationInput{id: "other", writer: "Cloud", title: tt.titles[1]}, []string{"其他:系列作品"})
			idx := publishTitles(t, append(books, wrong)...)
			all := func(string) bool { return true }
			for _, b := range books {
				f := idx.family(b.workID, all)
				if len(f.books) != len(books) || slices.Contains(f.books, wrong) {
					t.Fatalf("got %d members from %q, want %d", len(f.books), b.title, len(books))
				}
				if v := visibleWork(f, all, 0, 100, false); v.count != len(books) {
					t.Fatal("chapter titles merged editions")
				} else if v.name != tt.name {
					t.Errorf("heading %q, want %q", v.name, tt.name)
				}
			}
		})
	}
}

func TestWorkChapterGuards(t *testing.T) {
	for _, names := range [][2]string{
		{"星空", "星空 -hoshizora- 旅路"}, {"星空", "星空番外編"}, {"星空観測", "星空観測#XYZ"},
		{"星空観測", "星空観測2年目の旅"}, {"星空日記・青", "星空日記・白"}, {"ホシゾラ日記・春", "ホシゾラ日記・秋"},
		{"星空観測日記", "星空観測日記Finalist"}, {"星空観測日記", "星空観測日記番外編成"},
		{"星空旅行", "星空旅行者#1 新たな旅"}, {"空空空空#1 日記", "空空空空#2 春の旅"},
		{"星月荘", "星月荘 新たな旅"}, {"星月荘", "星月荘別館2《冬の日》"}, {"星月荘", "星月荘2《冬の日"},
		{"星月荘", "星月荘2《》"}, {"星月荘", "星月荘2024 新刊案内"}, {"星月荘", "星月荘2年目の旅"},
		{"星月荘", "星月荘2 《冬の日》別冊"}, {"星月荘", "星月荘2 2024年"}, {"星月", "星月2《冬の日》"},
	} {
		a := indexRecommendation(recommendationInput{id: "a", writer: "Sky", title: names[0]}, nil)
		b := indexRecommendation(recommendationInput{id: "b", writer: "Sky", title: names[1]}, nil)
		if len(publishTitles(t, a, b).links) != 0 {
			t.Errorf("unsafe chapter pair %q", names)
		}
	}
}

func TestWorkShortChapterWitness(t *testing.T) {
	main := indexRecommendation(recommendationInput{id: "main", library: "A", title: "星月荘", writer: "Sky"}, nil)
	var volumes []*indexedBook
	for i, title := range []string{"星月荘《雪の夜》", "星月荘2《夏の旅！》", "星月荘１０ 《新たな旅》 [DL版]", "星月荘11 冬の星空"} {
		volumes = append(volumes, indexRecommendation(recommendationInput{
			id: fmt.Sprint(9 - i), library: "B", title: title, writer: "Sky",
		}, nil))
	}
	other := indexRecommendation(recommendationInput{id: "other", library: "B", title: "星月荘3《別の本》", writer: "Cloud"}, nil)
	idx := publishTitles(t, append(volumes, main, other)...)
	all := func(string) bool { return true }
	onlyVolumes := func(lib string) bool { return lib == "B" }
	for _, b := range volumes {
		f := idx.family(b.workID, all)
		if v := visibleWork(f, all, 0, 10, false); v.name != "星月荘" || v.count != 5 || !slices.Equal(v.ids, []string{"9", "main", "8", "7", "6"}) {
			t.Errorf("from %q: heading %q, visible volumes %v", b.title, v.name, v.ids)
		}
		if len(idx.family(b.workID, onlyVolumes).books) != 1 {
			t.Errorf("hidden main title linked %q", b.title)
		}
	}
	disabled := indexRecommendation(recommendationInput{id: "disabled", title: "星月荘", writer: "Sky", excludeWork: true}, nil)
	if len(publishTitles(t, append(volumes, disabled)...).links) != 0 {
		t.Fatal("disabled library supplied a short main title")
	}
}

func TestWorkAnthologyWitness(t *testing.T) {
	var books []*indexedBook
	for i, title := range []string{"夏星空記", "朝星空図 + 夜星空図 (夏星空記) [翻訳]", "朝星空図", "夜星空図", "冬星空図", "別の本 (夏星空記)", "朝星空画", "星空図"} {
		books = append(books, indexRecommendation(recommendationInput{id: fmt.Sprint(i), library: fmt.Sprint(i), title: title, writer: "Sky"}, nil))
	}
	idx := publishTitles(t, books...)
	for _, b := range books[:5] {
		f := idx.family(b.workID, func(string) bool { return true })
		if len(f.books) != 5 || slices.ContainsFunc(f.books, func(a *indexedBook) bool { return !slices.Contains(books[:5], a) }) {
			t.Fatalf("wrong contents from %q: %d members", b.title, len(f.books))
		}
	}
	if len(idx.family(books[2].workID, func(lib string) bool { return lib != "1" }).books) != 1 {
		t.Fatal("invisible anthology connected distinct short names")
	}
}

func TestWorkChapterSequence(t *testing.T) {
	for _, titles := range [][]string{
		{"星空観測日記―星の物語― I", "星空観測日記II -星の物語-", "星空観測日記III -星の物語- + 特典", "星空観測日記Ⅳ -星の物語-"},
		{"COSMOS -夜空の星-", "COSMOS~夜空の星~ Ⅰ-Ⅱ", "COSMOS―夜空の星― II"},
		{"WINTER MOON 〜冬の星空〜", "WINTER MOON 2nd period", "Winter Moon 3rd PERIOD", "Winter Moon 11th period"},
		{"夜空の観測日記！〜第一話 305号室 春（36）〜", "夜空の観測日記- 第二話 601号室 冬(33)", "夜空の観測日記！3"},
		{"星空観測#1 冬", "星空観測#2 春", "星空観測#2.5 星", "星空観測2 #1 星"},
		{"星空 -hoshizora- 〈第1話〉", "星空 -hoshizora- 第三話", "星空 -hoshizora- 第十話", "星空 -hoshizora- 第十一話", "星空 -hoshizora- 第二十話", "星空 -hoshizora- 最終話"},
		{"星降る夜の観測日記", "星降る夜の観測日記2学期〜遠足編〜", "星降る夜の観測日記Final"},
	} {
		var prev *indexedBook
		for i, title := range titles {
			b := indexRecommendation(recommendationInput{id: fmt.Sprint(50 - i), writer: "Sky", title: title}, nil)
			if prev != nil && compareVolume(prev, b) >= 0 {
				t.Errorf("%q should precede %q", prev.title, title)
			}
			prev = b
		}
	}
}

func TestWorkVolumeBoundaries(t *testing.T) {
	book := func(id, title string) *indexedBook {
		return indexRecommendation(recommendationInput{id: id, library: id, title: title, writer: "Sky"}, nil)
	}
	for _, pair := range [][2]string{
		{"COSMOS -冬の夜空-", "COSMOS II -夏の夜空-"},
		{"夜空の観測日記II -COSMOS saga-", "海辺の観測日記III -COSMOS saga-"},
		{"COSMOS -冬の夜空-", "COSMOS -夏の夜空-"},
		{"COSMOS -冬の夜空-", "COSMOSII -冬の夜空-"},
		{"COSMOS -冬の夜空-", "COSMOS IIII -冬の夜空-"},
		{"WINTER MOON 〜冬の星空〜", "WINTER MOON 2nd anniversary"},
		{"WINTER MOON 〜冬の星空〜", "WINTER MOON 2th period"},
		{"WINTER MOON 〜冬の星空〜", "WINTER MOON 11st period"},
		{"WINTER MOON 〜冬の星空〜", "WINTER MOON 2nd period special"},
		{"WINTER MOON 〜冬の星空〜", "WINTER MOON 3rd periodical"},
		{"WINTER MOON 〜冬の星空〜", "WINTER MOON 〜夏の星空〜"},
	} {
		if len(publishTitles(t, book("a", pair[0]), book("b", pair[1])).links) != 0 {
			t.Errorf("unsafe volume link %q", pair)
		}
	}
	a, b, c := book("a", "COSMOS -冬の夜空-"), book("b", "COSMOS II -冬の夜空-"), book("c", "COSMOS II - 特装版 小冊子付き")
	idx := publishTitles(t, a, b, c)
	if len(idx.family(a.workID, func(lib string) bool { return lib != "b" }).books) != 1 {
		t.Fatal("a hidden volume linked a supplement to the first volume")
	}
	main, first, second := book("m", "夜空の観測日記"), book("x", "夜空の観測日記！第一話 春"), book("y", "夜空の観測日記！第二話 冬")
	idx = publishTitles(t, main, first, second)
	if len(idx.family(first.workID, func(lib string) bool { return lib != "m" }).books) != 1 {
		t.Fatal("a hidden main title linked two episode captions")
	}
	explicit := indexRecommendation(recommendationInput{title: "WINTER MOON 2nd period", writer: "Sky", number: "7"}, nil)
	if explicit.workOrder != volumeKey("7").String {
		t.Fatal("overrode metadata volume")
	}
	profile := indexRecommendation(recommendationInput{title: "北の夜空の観測日記 第二話 冬(33)", writer: "Sky", number: "7"}, nil)
	if profile.workOrder != volumeKey("7").String {
		t.Fatal("a number in an episode subtitle overrode metadata")
	}
	collection := book("set", "北の夜空の観測日記 第二話 冬(3-5)")
	if collection.workOrder != volumeKey("3").String+"/"+volumeKey("5").String {
		t.Fatal("lost an explicit range after an episode title")
	}
}

func TestWorkSupplementUsesPrintedNumber(t *testing.T) {
	book := func(id, title, number string) *indexedBook {
		return indexRecommendation(recommendationInput{id: id, writer: "Sky", title: title, number: number}, nil)
	}
	volume := book("a", "COSMOS II -冬の夜空-", "1")
	extra := book("b", "COSMOS II - 特装版 小冊子", "5")
	other := book("c", "COSMOS III - 特装版 小冊子", "1")
	f := publishTitles(t, volume, extra, other).family(volume.workID, func(string) bool { return true })
	if len(f.books) != 2 || !slices.Contains(f.books, extra) || slices.Contains(f.books, other) {
		t.Error("supplements must match the printed volume, regardless of metadata sort order")
	}
	set := book("d", "COSMOS -冬の夜空- I-II", "5")
	if len(publishTitles(t, set, extra).links) != 0 {
		t.Error("a range must not attest a single-volume supplement")
	}
}

func TestWorkUnnumberedCaptionKeepsHeading(t *testing.T) {
	a := indexRecommendation(recommendationInput{id: "a", writer: "Sky", title: "WINTER MOON -冬の星空-"}, nil)
	b := indexRecommendation(recommendationInput{id: "b", writer: "Sky", title: "WINTER MOON -夏の星空-"}, nil)
	f := family{id: a.workID, books: []*indexedBook{a, b}}
	if v := visibleWork(f, func(string) bool { return true }, 0, 2, false); v.name != a.workName {
		t.Fatalf("two unmarked captions lost their heading: %q", v.name)
	}
}

func TestEpisodeDoesNotRenameAnthology(t *testing.T) {
	var books []*indexedBook
	for i, title := range []string{"北の夜空の観測日記", "北の夜空の観測日記 第六話", "星空アンソロジー 1", "星空アンソロジー 2", "星空アンソロジー 3"} {
		writer := "Sky"
		if i >= 2 {
			writer = "Anthology"
		}
		books = append(books, indexRecommendation(recommendationInput{id: fmt.Sprint(i), title: title, writer: writer}, nil))
	}
	idx := publishTitles(t, books...)
	// An extracted episode also shares artwork with its source anthology.
	a, b := books[1], books[2]
	idx.links[a.workID] = append(idx.links[a.workID], workLink{a, b})
	idx.links[b.workID] = append(idx.links[b.workID], workLink{b, a})
	all := func(string) bool { return true }
	if v := visibleWork(idx.family(a.workID, all), all, 0, 10, false); v.name != "星空アンソロジー" || v.count != 5 {
		t.Fatalf("got %q (%d)", v.name, v.count)
	}
}

func TestWorkParallelSources(t *testing.T) {
	var books []*indexedBook
	for i, title := range []string{"夏星空記", "朝星空図 + 夜星空図 (夏星空記)", "冬星空図", "秋星空記", "雪星空図 + 雨星空図 (秋星空記)"} {
		books = append(books, indexRecommendation(recommendationInput{id: fmt.Sprint(i), title: title, writer: "Sky"}, nil))
	}
	idx := publishTitles(t, books...)
	all := func(string) bool { return true }
	if len(idx.family(books[2].workID, all).books) != 1 || len(idx.family(books[0].workID, all).books) != 2 {
		t.Fatal("ambiguous story suffix bridged unrelated publications")
	}
}
