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

const volumeSuffix = `(?i)(?:第|vol(?:ume)?\.?)?\s*([0-9]+(?:\.[0-9]+)?)(?:\s*[-+~〜–—]\s*([0-9]+(?:\.[0-9]+)?))?\s*[巻卷話话册]?`

// Edition notes occur both before and after a volume range.
const compilation = `(?:soushuuhen|[总總総]集[篇編编]?|整理合集)`

var editionSuffix = regexp.MustCompile(`(?i)(?:\s+(?:` + compilation + `|[无無]修(?:正)?)|\s*\((?:オリジナル|原创|原創)\))+$`)
var collectionEnd = regexp.MustCompile(`(?i)\s+` + compilation + `$`)
var releaseCredit = regexp.MustCompile(`(?i)[])]\s+(?:x[0-9]{3,5}|[^\s()\[\]]{0,16}(?:[汉漢]化[组組]|[無无]修正化))$`)
var rangeNotes = regexp.MustCompile(`([0-9]+\s*[-+~〜–—]\s*[0-9]+)(?:全|\+[^0-9].*|[無无]修.*)$`)
var profileSuffix = regexp.MustCompile(`\s+\([0-9]{5,12}\)(?:\s+[0-9]{4}[./-][0-9]{1,2}[./-][0-9]{1,2})?(?:\.[0-9]{1,3})?$`)

var bareVolume = regexp.MustCompile("^" + volumeSuffix + "$")
var seriesNumber = regexp.MustCompile(volumeSuffix + `[)\]]?$`)

// Strip only balanced edge groups. Parentheses inside the actual title still
// participate in matching. Never change the display title or the search field.
func recommendationTitle(raw string) string {
	title, _ := splitRecommendationTitle(raw)
	return recommendationKey(title)
}

// Keep spelling and spaces for the series heading. A release prefix can also
// disambiguate namesakes in archives without creator metadata.
func splitRecommendationTitle(raw string) (title, prefix string) {
	title = strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r >= 0xff01 && r <= 0xff5e:
			r -= 0xfee0
		case r == '【':
			r = '['
		case r == '】':
			r = ']'
		}
		return r
	}, raw))
	// Remove suffixes before the publisher/event prefix so a bracketed work
	// name followed by an ID can still stand on its own.
	for len(title) > 0 {
		last := title[len(title)-1]
		if last != ']' && last != ')' {
			if at := releaseCredit.FindStringIndex(title); at != nil {
				title = title[:at[0]+1]
				continue
			}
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
		suffix := strings.ToLower(title[start+1 : len(title)-1])
		// A bare [12345] is usually an archive ID. Keep bracketed volumes
		// when the suffix contains an explicit volume marker.
		if bareVolume.MatchString(suffix) && (last == ')' || strings.Trim(suffix, "0123456789") != "") {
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
		if close == ']' && prefix == "" {
			prefix = writerKey(title[1:end])
		}
		title = strings.TrimSpace(title[end+1:])
	}
	title = strings.TrimSpace(strings.TrimLeft(title, "_"))
	// A distribution platform can precede the actual title without brackets.
	const platform = "pixiv fanbox "
	if len(title) > len(platform) && strings.EqualFold(title[:len(platform)], platform) {
		title = strings.TrimSpace(title[len(platform):])
	}
	// Only drop a translation when both halves identify the same
	// volume or both explicitly say this is an omnibus.
	if left, right, ok := strings.Cut(title, " - "); ok && strings.ContainsFunc(right, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		a, b := seriesNumber.FindStringSubmatch(left), seriesNumber.FindStringSubmatch(right)
		if len(a) > 0 && len(b) > 0 && a[1] == b[1] && a[2] == b[2] ||
			collectionEnd.MatchString(left) && collectionEnd.MatchString(right) {
			title = left
		}
	}
	title = editionSuffix.ReplaceAllString(title, "")
	if base, ok := strings.CutSuffix(title, "合集"); ok && utf8.RuneCountInString(strings.TrimSpace(base)) >= 3 {
		title = strings.TrimSpace(base)
	}
	title = rangeNotes.ReplaceAllString(title, "$1")
	return title, prefix
}

func recommendationKey(title string) string {
	title = strings.ToLower(title)
	if conventionOnly.MatchString(title) {
		return ""
	}
	key := strings.Map(func(r rune) rune {
		if titleRune(r) {
			return r
		}
		return -1
	}, title)
	if utf8.RuneCountInString(key) < 2 || bareVolume.MatchString(key) {
		return ""
	}
	return key
}

func titleRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r)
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

// Parse before stripping punctuation. A range sorts by its first then last
// volume, and 4.5 is distinct from 45 even if the title-search keys match.
func titleStem(title, key, number string) (string, int, string) {
	if key != "" {
		if at := seriesNumber.FindStringSubmatchIndex(title); at != nil {
			start := title[at[2]:at[3]]
			whole, _, _ := strings.Cut(start, ".")
			if len(whole) <= 5 {
				if stem := recommendationKey(editionSuffix.ReplaceAllString(title[:at[0]], "")); stem != "" {
					n, _ := strconv.Atoi(whole)
					order := volumeKey(start).String
					if at[4] >= 0 {
						order += "/" + volumeKey(title[at[4]:at[5]]).String
					}
					return stem, n, order
				}
			}
		}
	}
	if order := volumeKey(number); order.Valid {
		return key, 1, order.String
	}
	return key, 1, volumeKey("1").String
}

var publicationPrefix = regexp.MustCompile(`(?i)^(?:comic\s|magazine\s|コミック|月刊|週刊|周刊|季刊|雑誌|杂志|雜誌)`)
var monthlyIssue = regexp.MustCompile(`(?i)((?:19|20)[0-9]{2})(?:年|-)(0?[1-9]|1[012])(?:月[号號])?(?:\s*vol\.?\s*[0-9]+)?$`)

// Contributors change between issues. Keep the full credits for search and
// recommendations, and use the publication and issue for series identity.
func (b *indexedBook) indexPeriodical(title string) bool {
	if b.pages < 150 || !publicationPrefix.MatchString(title) {
		return false
	}
	if date := monthlyIssue.FindStringSubmatch(title); date != nil {
		year, _ := strconv.Atoi(date[1])
		month, _ := strconv.Atoi(date[2])
		b.stem = recommendationKey(strings.TrimSuffix(title, date[0]))
		b.volume = year*100 + month
		b.workOrder = volumeKey(strconv.Itoa(b.volume)).String
		return true
	}
	return b.key != b.stem && !strings.Contains(b.workOrder, "/")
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
	// Only a small fraction of the posting hits need a local comparison.
	// Let a subtitle lower the full-title Dice score without losing the
	// common name. A weak hit is never proof of identical artwork.
	if shared >= 7 && src.workCreator == other.workCreator {
		n := min(len(src.pairs), len(other.pairs))
		if 5*shared >= 4*n && src.sharesLocalName(other) {
			return .6 + .09*float64(shared)/float64(n)
		}
	}
	return 0
}

// Preserve numbers in both the display title and the exact work key. A
// small leading number may be a variable only when the rest of the name
// agrees across releases. Dates and file identifiers do not qualify.
func titleBody(key string) string {
	i, n := 0, 0
	for i < len(key) && i < 3 && key[i] >= '0' && key[i] <= '9' {
		n = n*10 + int(key[i]-'0')
		i++
	}
	if n == 0 || i > 2 || i == len(key) || strings.HasPrefix(key[i:], "月") || strings.HasPrefix(key[i:], "日") {
		return key
	}
	return key[i:]
}
