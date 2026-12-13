package catalog

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var conventionOnly = regexp.MustCompile(`^\(c[0-9]+\)$`)
var bareVolume = regexp.MustCompile("^(?:第|vol(?:ume)?)?[0-9]+[巻卷話话册]?$")

// Strip only balanced edge groups. Parentheses inside the actual title still
// participate in matching. Never change the display title or the search field.
func recommendationTitle(raw string) string {
	title := strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r >= 0xff01 && r <= 0xff5e:
			r -= 0xfee0
		case r == '【':
			r = '['
		case r == '】':
			r = ']'
		}
		return unicode.ToLower(r)
	}, raw))
	// Remove suffixes before the publisher/event prefix so a bracketed work
	// name followed by an ID can still stand on its own.
	for len(title) > 0 {
		last := title[len(title)-1]
		if last != ']' && last != ')' {
			break
		}
		start := strings.LastIndexByte(title, '[')
		if last == ')' {
			start = strings.LastIndexByte(title, '(')
		}
		if start <= 0 {
			break
		}
		if strings.ContainsAny(title[start+1:len(title)-1], "[]()") {
			break
		}
		if last == ')' && bareVolume.MatchString(title[start+1:len(title)-1]) {
			break
		}
		title = strings.TrimSpace(title[:start])
	}
	for len(title) > 0 && (title[0] == '[' || title[0] == '(') {
		close := byte(']')
		if title[0] == '(' {
			close = ')'
		}
		end := strings.IndexByte(title, close)
		if end < 0 || end == len(title)-1 {
			break
		}
		if strings.ContainsRune(title[1:end], rune(title[0])) {
			break
		}
		title = strings.TrimSpace(title[end+1:])
	}
	if conventionOnly.MatchString(title) {
		return ""
	}
	key := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) {
			return r
		}
		return -1
	}, title)
	if utf8.RuneCountInString(key) < 2 || bareVolume.MatchString(key) {
		return ""
	}
	return key
}

// Each adjacent Unicode pair contributes one vote, even if repeated.
func titlePairs(key string) []string {
	var pairs []string
	prev := -1
	for i, r := range key {
		if prev >= 0 {
			pairs = append(pairs, key[prev:i+utf8.RuneLen(r)])
		}
		prev = i
	}
	slices.Sort(pairs)
	return slices.Compact(pairs)
}

var seriesNumber = regexp.MustCompile("(?:第|vol(?:ume)?)?([0-9]{1,5})[巻卷話话册]?$")

func titleStem(key string) (string, int) {
	if at := seriesNumber.FindStringSubmatchIndex(key); at != nil && utf8.RuneCountInString(key[:at[0]]) >= 2 {
		n, _ := strconv.Atoi(key[at[2]:at[3]])
		return key[:at[0]], n
	}
	return key, 1
}

func titleSimilarity(src, other *indexedBook, shared int) float64 {
	a, b := src.key, other.key
	total := len(src.pairs) + len(other.pairs)
	if a == b {
		return 1
	}
	if src.stem == other.stem {
		return .96
	}
	shorter, longer := a, b
	if len(a) > len(b) {
		shorter, longer = b, a
	}
	score := 2 * float64(shared) / float64(total)
	// A full series stem followed by a volume number or subtitle is stronger
	// evidence than a few scattered pairs in common.
	if strings.HasPrefix(longer, shorter) {
		if utf8.RuneCountInString(shorter) >= 4 {
			return .8 + .15*score
		}
	}
	if shared >= 2 && score >= .7 {
		return min(.94, score)
	}
	return 0
}
