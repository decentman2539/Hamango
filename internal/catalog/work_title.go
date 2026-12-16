package catalog

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Byte offsets into the normalized stem, shortest name first. Keep the
// boundaries inline so reindexing does not allocate a slice per book.
type titleFeatures struct {
	ends          [12]uint16
	start, count  uint8
	inferredOrder bool
}

func (b *indexedBook) localName(i int) string {
	return b.stem[b.local.start:b.local.ends[i]]
}

// Recommendation only. Compare the ends of a locally aligned name after
// the first differing rune. At most one insertion, deletion or substitution
// may separate the two names. No edit matrix or substring allocations.
func nearName(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) > len(b)+utf8.UTFMax || len(b) > len(a)+utf8.UTFMax {
		return false
	}
	for len(a) > 0 && len(b) > 0 {
		x, n := utf8.DecodeRuneInString(a)
		y, m := utf8.DecodeRuneInString(b)
		if x != y {
			return a[n:] == b[m:] || a[n:] == b || a == b[m:]
		}
		a, b = a[n:], b[m:]
	}
	return utf8.RuneCountInString(a)+utf8.RuneCountInString(b) == 1
}

func (b *indexedBook) sharesLocalName(other *indexedBook) bool {
	for i := range int(b.local.count) {
		name := b.localName(i)
		for j := range int(other.local.count) {
			candidate := other.localName(j)
			if len(candidate) > len(name)+utf8.UTFMax {
				break
			}
			if nearName(name, candidate) {
				return true
			}
		}
	}
	return false
}

// UUIDs and monthly export ranges identify downloads, not volumes.
var releaseBatch = regexp.MustCompile("(?i)[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}|(?:19|20)[0-9]{4} *[-~〜] *(?:19|20)[0-9]{4}")

// Compare only prefixes ending at observed boundaries. This finds the longest
// aligned main title without splitting every English phrase at its first word.
func (b *indexedBook) localTitle(title string) titleFeatures {
	if b.workCreator == "" || b.periodical || len(b.pairs) < 5 || len(b.stem) < 8 || len(b.stem) > 65535 {
		return titleFeatures{}
	}
	if (strings.Count(title, "-") >= 4 || strings.Count(title, "20")+strings.Count(title, "19") >= 2) && releaseBatch.MatchString(title) {
		return titleFeatures{}
	}
	body := titleBody(b.stem)
	skip := len(b.stem) - len(body)
	f := titleFeatures{start: uint8(skip)}
	order := b.stem[:skip]
	end, letters, cjk := 0, 0, 0
	// Only the first few boundaries are useful for very long release names.
	emit := func(key string, explicit bool) {
		pos := uint16(len(key) + int(f.start))
		if int(f.count) == len(f.ends) || len(key) < 8 || f.count > 0 && pos <= f.ends[f.count-1] {
			return
		}
		if letters < 8 || cjk < 4 && (!explicit || letters < 12) {
			return
		}
		f.ends[f.count] = pos
		f.count++
	}
	for _, r := range title {
		if end == len(body) {
			break
		}
		if titleRune(r) {
			if skip > 0 {
				skip--
				continue
			}
			ch, width := utf8.DecodeRuneInString(body[end:])
			end += width
			if unicode.IsLetter(ch) {
				letters++
				if ch >= 0x3000 && (unicode.Is(unicode.Han, ch) || unicode.Is(unicode.Katakana, ch) || unicode.Is(unicode.Hiragana, ch)) {
					cjk++
				}
			}
			continue
		}
		if letters < 8 || !(unicode.IsSpace(r) || strings.ContainsRune(":-–—~〜「『(", r)) {
			continue
		}
		stem := body[:end]
		if stem[end-1] >= '0' && stem[end-1] <= '9' {
			if at := seriesNumber.FindStringSubmatchIndex(stem); at != nil && at[3]-at[2] <= 3 {
				emit(stem[:at[0]], true)
				if order == "" && f.count > 0 {
					order = stem[at[2]:at[3]]
				}
			}
		} else {
			emit(stem, !unicode.IsSpace(r))
		}
	}
	if cjk >= 4 && strings.HasSuffix(body, "complete") {
		body = strings.TrimSuffix(body, "complete")
		letters -= len("complete")
	}
	emit(body, true)
	// An explicit volume (including ranges and decimals) takes precedence.
	if f.count > 0 && order != "" && b.stem == b.key && b.number == "" {
		b.workOrder = volumeKey(order).String
		f.inferredOrder = true
	}
	return f
}

type titleStats struct{ anchors, groups, links, common int }

// Treat the same boundary used by many unrelated creators as boilerplate.
// Count credits rather than volumes so a long-running series is not penalized.
func commonHeading(books []*indexedBook) bool {
	var creators [4]string
	n := 0
	for _, b := range books {
		if !slices.Contains(creators[:n], b.workCreator) {
			if n == len(creators) {
				return true
			}
			creators[n] = b.workCreator
			n++
		}
	}
	return false
}

// Each exact work may choose only one recurring name. Otherwise a longer
// title with two valid boundaries could bridge unrelated families.
// Store singleton postings inline and only allocate lists for shared names.
func localTitleEvidence(ctx context.Context, candidates map[string]*indexedBook) ([]workLink, titleStats) {
	type anchor struct {
		name     string
		numbered bool
	}
	var stats titleStats
	first := make(map[anchor]*indexedBook, len(candidates))
	repeated := map[anchor][]*indexedBook{}
	for _, b := range candidates {
		if ctx.Err() != nil {
			return nil, stats
		}
		for i := range int(b.local.count) {
			stats.anchors++
			key := anchor{b.localName(i), b.local.start != 0}
			a := first[key]
			if a == nil {
				first[key] = b
				continue
			}
			if repeated[key] == nil {
				repeated[key] = []*indexedBook{a, b}
			} else {
				repeated[key] = append(repeated[key], b)
			}
		}
	}
	type group struct {
		name  string
		books []*indexedBook
	}
	var groups []group
	best := map[string]string{}
	for key, books := range repeated {
		if ctx.Err() != nil {
			return nil, stats
		}
		if commonHeading(books) {
			stats.common++
			continue
		}
		slices.SortFunc(books, func(a, b *indexedBook) int { return cmp.Compare(a.workCreator, b.workCreator) })
		for len(books) > 0 {
			end := 1
			for end < len(books) && books[end].workCreator == books[0].workCreator {
				end++
			}
			same := books[:end]
			books = books[end:]
			if !slices.ContainsFunc(same, func(b *indexedBook) bool { return b.workID != same[0].workID }) {
				continue
			}
			groups = append(groups, group{key.name, same})
			for _, b := range same {
				prev := best[b.workID]
				if len(key.name) > len(prev) {
					best[b.workID] = key.name
				}
			}
		}
	}
	var links []workLink
	for _, g := range groups {
		if ctx.Err() != nil {
			return nil, stats
		}
		books := slices.DeleteFunc(g.books, func(b *indexedBook) bool { return best[b.workID] != g.name })
		if len(books) < 2 {
			continue
		}
		before := len(links)
		links = linkWitnesses(links, books)
		if len(links) > before {
			stats.groups++
		}
	}
	stats.links = len(links)
	return links, stats
}
