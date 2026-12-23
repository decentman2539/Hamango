package catalog

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const episodeNumber = `([一二三四五六七八九]?十[一二三四五六七八九]?|[一二三四五六七八九]|[0-9]{1,3})`

var (
	hashChapter     = regexp.MustCompile(`^(.+?)(?:[ ]?([1-9][0-9]?))? *# *([0-9]{1,3}(?:\.[0-9]+)?)(?:$|[^0-9.])`)
	aliasChapter    = regexp.MustCompile(`^([\p{Han}ぁ-んァ-ヶー]{2,}) +-[A-Za-z][A-Za-z ]*- +[〈「]?(?:第` + episodeNumber + `|最終)[話话巻卷]`)
	episodeChapter  = regexp.MustCompile(`^(.+?)[ !〜~-]+第` + episodeNumber + `[話话](?:$|[ 「〜~-])`)
	partChapter     = regexp.MustCompile(`(?i)^(.+?) +part *[1-9][0-9]{0,2}$`)
	subtitleChapter = regexp.MustCompile(`^([\p{Han}ぁ-んァ-ヶー]{3,4})([1-9][0-9]{0,2})?(?: *《([^《》]+)》| +([\p{Han}ぁ-んァ-ヶー]{3,}))$`)
	termChapter     = regexp.MustCompile(`([1-9][0-9]?)学期(?:$|[ 〜~:「])`)
	pairedSource    = regexp.MustCompile(`^\s*[（(]([\p{Han}ぁ-んァ-ヶー]{4,})[）)]`)
)

// Parsing a number here only affects presentation. In particular, it cannot
// trigger a search for an excerpt at the end of an unrelated compilation.
func (b *indexedBook) chapterOrder(season, part string) {
	if b.number != "" || b.stem != b.key {
		return
	}
	b.workOrder = volumeKey(season).String
	if season == "" {
		b.workOrder = "~" // Final installments follow all numeric orders.
	}
	if part != "" {
		b.workOrder += ":" + volumeKey(part).String
	}
	b.local.inferredOrder = true
}

// Explicit episodes accept Arabic numerals and ordinary kanji numbers 1–99.
func chapterNumber(s string) string {
	if s == "" || s[0] < utf8.RuneSelf {
		return s
	}
	digit := func(s string) int {
		if s == "" {
			return 0
		}
		return strings.Index("〇一二三四五六七八九", s) / len("〇")
	}
	if tens, units, ok := strings.Cut(s, "十"); ok {
		return strconv.Itoa(max(1, digit(tens))*10 + digit(units))
	}
	return strconv.Itoa(digit(s))
}

func cjkName(s string, min int) bool {
	if utf8.RuneCountInString(s) < min || strings.IndexFunc(s, func(r rune) bool { return !titleCJK(r) }) >= 0 {
		return false
	}
	first, _ := utf8.DecodeRuneInString(s)
	return strings.IndexFunc(s, func(r rune) bool { return r != first }) >= 0
}

// Distinct subtitles can corroborate each other only at explicit chapter
// boundaries. Ordinary spaces still need a separate edition of the main name.
func (b *indexedBook) chapterName(title string) string {
	if b.workCreator == "" || b.periodical || b.workName == "" || len(b.pairs) < 3 {
		return ""
	}
	// A separate 前編 / 後編 is a chapter designation. Reuse the same
	// creator and visible-heading checks as numbered installments.
	if at := strings.LastIndexFunc(title, unicode.IsSpace); at > 0 {
		part := strings.TrimSpace(title[at:])
		var order string
		switch part {
		case "前編", "前篇", "前编":
			order = "1"
		case "中編", "中篇", "中编":
			order = "2"
		case "後編", "後篇", "后篇", "后编":
			order = "3"
		}
		if order != "" {
			if base := strings.TrimSpace(title[:at]); cjkName(base, 5) && base != "リクエスト" {
				b.chapterOrder(order, "")
				return base
			}
		}
	}
	if strings.Contains(title, "#") {
		if m := hashChapter.FindStringSubmatch(title); m != nil && cjkName(m[1], 4) {
			season := m[2]
			if season == "" {
				season = "1"
			}
			b.chapterOrder(season, m[3])
			return m[1]
		}
	}
	if base, sub, ok := strings.Cut(title, "。「"); ok && strings.HasSuffix(sub, "」") && len(sub) > len("」") && cjkName(base, 5) {
		return base
	}
	if b.taggedSeries {
		if base, sub, ok := strings.Cut(title, "・"); ok && cjkName(base, 5) {
			r, n := utf8.DecodeRuneInString(sub)
			next, _ := utf8.DecodeRuneInString(sub[n:])
			if unicode.Is(unicode.Han, r) && (n == len(sub) || unicode.IsSpace(next) || strings.ContainsRune("ー〜~-", next)) {
				return base
			}
		}
	}
	return ""
}

// Each branch needs a separately published main title by the same creator.
func (b *indexedBook) chapterBranch(title string) string {
	if b.chapter != "" {
		return recommendationKey(b.chapter)
	}
	if b.stem != b.key && strings.HasSuffix(b.stem, "part") {
		if m := partChapter.FindStringSubmatch(title); m != nil && cjkName(m[1], 5) {
			return recommendationKey(m[1])
		}
	}
	if strings.HasSuffix(title, "》") || strings.Contains(title, " ") && strings.ContainsAny(title, "123456789") {
		if m := subtitleChapter.FindStringSubmatch(title); m != nil && cjkName(m[1], 3) {
			// Longer names already go through localTitle's longest-name
			// and common-heading checks.
			quoted := strings.ContainsFunc(m[3], titleRune)
			numbered := m[2] != "" && m[4] != ""
			if quoted || numbered {
				if m[2] != "" {
					b.chapterOrder(m[2], "")
				}
				return recommendationKey(m[1])
			}
		}
	}
	if at := strings.IndexAny(title, "~〜"); at > 0 {
		mark, width := utf8.DecodeRuneInString(title[at:])
		if len(title) > at+2*width && strings.HasSuffix(title, string(mark)) && cjkName(strings.TrimSpace(title[:at]), 4) {
			return recommendationKey(title[:at])
		}
	}
	if strings.Contains(title, " -") {
		if m := aliasChapter.FindStringSubmatch(title); m != nil {
			b.chapterOrder(chapterNumber(m[2]), "")
			return recommendationKey(m[1])
		}
	}
	if base, sub, ok := strings.Cut(title, "番外編"); ok && cjkName(strings.TrimSpace(base), 5) {
		r, _ := utf8.DecodeRuneInString(sub)
		if sub == "" || unicode.IsSpace(r) || strings.ContainsRune("〜~-「", r) {
			return recommendationKey(base)
		}
	}
	if len(title) > 5 && strings.EqualFold(title[len(title)-5:], "final") {
		if base := strings.TrimSpace(title[:len(title)-5]); cjkName(base, 5) {
			b.chapterOrder("", "")
			return recommendationKey(base)
		}
	}
	if strings.Contains(title, "学期") {
		if at := termChapter.FindStringSubmatchIndex(title); at != nil && cjkName(title[:at[0]], 8) {
			b.chapterOrder(title[at[2]:at[3]], "")
			return recommendationKey(title[:at[0]])
		}
	}
	return ""
}

// A joint release can name two parallel stories and cite their parent in
// parentheses. Require both titles to differ only in the first character
// and the parent to repeat the start of their shared suffix. Free-standing
// publication notes and ordinary parentheses carry no such evidence.
func (b *indexedBook) pairedStories() (source, suffix string) {
	left, right, ok := strings.Cut(b.workName, " + ")
	if !ok || !cjkName(left, 4) || !cjkName(right, 4) || left == right {
		return "", ""
	}
	_, i := utf8.DecodeRuneInString(left)
	_, j := utf8.DecodeRuneInString(right)
	if left[i:] != right[j:] {
		return "", ""
	}
	_, rest, ok := strings.Cut(b.title, b.workName)
	if !ok {
		return "", ""
	}
	parent := pairedSource.FindStringSubmatch(rest)
	if parent == nil || !strings.Contains(parent[1], string([]rune(left[i:])[:2])) {
		return "", ""
	}
	return recommendationKey(parent[1]), recommendationKey(left[i:])
}
