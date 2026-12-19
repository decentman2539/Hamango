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
