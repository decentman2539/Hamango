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
	short         uint8 // first offsets require an independently published name
	inferredOrder bool
	omnibus       uint16 // explicit multiword name before a compilation marker
	marked        uint16 // short name followed by a volume marker, not bare digits
}

func (b *indexedBook) localName(i int) string {
	return b.stem[b.local.start:b.local.ends[i]]
}

// Compare the ends of a locally aligned name after
// the first differing rune. At most one insertion, deletion or substitution
// may separate the two names. In a series match this is only supporting
// evidence for four ordered page matches, never an independent link.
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
	for i := int(b.local.short); i < int(b.local.count); i++ {
		name := b.localName(i)
		for j := int(other.local.short); j < int(other.local.count); j++ {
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
var omnibusStart = regexp.MustCompile("(?i)^(?:" + compilation + `|compilation)(?:$|[ +:~-]|[0-9])`)

func titleCJK(r rune) bool {
	// The Japanese prolonged sound mark has the Common script property.
	return r >= 0x3000 && (r == 'ー' || unicode.Is(unicode.Han, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hiragana, r))
}

type nameBoundary uint8

const (
	wordSpace nameBoundary = iota
	titleBreak
	volumeMarker
)

// Return whether this boundary supports a sort hint, including a repeat
// of a name already recorded at the space before a volume number.
func (f *titleFeatures) record(name string, boundary nameBoundary, letters, cjk, pairs int) bool {
	if int(f.count) == len(f.ends) || len(name) < 8 {
		return false
	}
	pos := uint16(len(name) + int(f.start))
	short := letters < 8
	if short {
		// Never strip a leading year or infer a fuzzy match from a short name.
		if f.start != 0 || cjk < 5 || cjk != utf8.RuneCountInString(name) || name == "リクエスト" {
			return false
		}
		if boundary == volumeMarker {
			f.marked = pos
		}
	} else if pairs < 5 {
		return false
	} else if cjk < 4 && (boundary == wordSpace || letters < 12) {
		if boundary != volumeMarker || f.start != 0 || letters < 10 {
			return false
		}
		f.marked = pos
		return true
	}
	if f.count > 0 && pos <= f.ends[f.count-1] {
		return pos == f.ends[f.count-1]
	}
	if short {
		f.short++
	}
	f.ends[f.count] = pos
	f.count++
	return true
}

// Compare only prefixes ending at observed boundaries. This finds the longest
// aligned main title without splitting every English phrase at its first word.
func (b *indexedBook) localTitle(title string) titleFeatures {
	if b.workCreator == "" || b.periodical || len(b.pairs) < 4 || len(b.stem) < 8 || len(b.stem) > 65535 {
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
	emit := func(key string, boundary nameBoundary) bool {
		// Count only the proposed name. An attached Vol or 第…巻 must
		// not let a short title pass the long-title threshold.
		nameLetters, nameCJK := letters, cjk
		for _, r := range body[len(key):end] {
			if unicode.IsLetter(r) {
				nameLetters--
				if titleCJK(r) {
					nameCJK--
				}
			}
		}
		return f.record(key, boundary, nameLetters, nameCJK, len(b.pairs))
	}
	for pos, r := range title {
		if end == len(body) {
			break
		}
		if titleRune(r) {
			if skip > 0 {
				skip--
				continue
			}
			if cjk >= 8 && r >= '1' && r <= '9' && strings.HasSuffix(title, "編") && end > 0 && !strings.ContainsAny(body[:end], "0123456789") {
				next, _ := utf8.DecodeRuneInString(title[pos+1:])
				if titleCJK(next) && emit(strings.TrimSuffix(body[:end], "第"), volumeMarker) && order == "" {
					order = string(r)
				}
			}
			if cjk >= 5 && letters < 8 && (r == '総' || r == '總' || r == '总') && omnibusStart.MatchString(title[pos:]) {
				emit(body[:end], titleBreak)
			}
			ch, width := utf8.DecodeRuneInString(body[end:])
			end += width
			if unicode.IsLetter(ch) {
				letters++
				if titleCJK(ch) {
					cjk++
				}
			}
			continue
		}
		if letters < 5 || !(unicode.IsSpace(r) || strings.ContainsRune(":-–—~〜「『(", r) || r == '|' && cjk >= 4) {
			continue
		}
		stem := body[:end]
		last, width := utf8.DecodeLastRuneInString(stem)
		if strings.ContainsRune("巻卷話话册", last) {
			last, _ = utf8.DecodeLastRuneInString(stem[:end-width])
		}
		if last >= '0' && last <= '9' {
			if at := seriesNumber.FindStringSubmatchIndex(stem); at != nil && at[3]-at[2] <= 3 {
				boundary := titleBreak
				if at[2] > at[0] || at[3] < end {
					boundary = volumeMarker
				}
				if emit(stem[:at[0]], boundary) && order == "" {
					order = subtitleNumber(title[:pos], stem[at[2]:at[3]])
				}
			}
		} else if unicode.IsSpace(r) {
			// Ordinary spaces in Latin names are ambiguous. Only an
			// explicitly marked compilation can establish the full phrase.
			if letters >= 12 && cjk == 0 && f.start == 0 &&
				omnibusStart.MatchString(title[pos+utf8.RuneLen(r):]) && strings.ContainsFunc(strings.TrimSpace(title[:pos]), unicode.IsSpace) {
				f.omnibus = uint16(end)
			}
			emit(stem, wordSpace)
		} else {
			emit(stem, titleBreak)
		}
	}
	if cjk >= 4 && strings.HasSuffix(body, "complete") {
		emit(strings.TrimSuffix(body, "complete"), titleBreak)
	} else {
		emit(body, titleBreak)
	}
	// An explicit volume (including ranges and decimals) takes precedence.
	if f.count > 0 && order != "" && b.stem == b.key && b.number == "" {
		b.workOrder = volumeKey(order).String
		f.inferredOrder = true
	}
	return f
}

// The normalized key loses the decimal point. Recover it only from the
// original number directly before this boundary.
func subtitleNumber(title, digits string) string {
	if last, width := utf8.DecodeLastRuneInString(title); strings.ContainsRune("巻卷話话册", last) {
		title = title[:len(title)-width]
	}
	if n := len(digits) + 1; len(title) >= n {
		raw := title[len(title)-n:]
		if whole, part, ok := strings.Cut(raw, "."); ok && whole != "" && part != "" && whole+part == digits {
			return raw
		}
	}
	return digits
}

func (b *indexedBook) hasShortTitle(main *indexedBook) bool {
	if b.workCreator != main.workCreator || len(main.stem) >= len(b.stem) {
		return false
	}
	for i := range int(b.local.short) {
		if b.localName(i) == main.stem {
			return true
		}
	}
	return false
}

// Walk the normalized stem and actual word boundaries in parallel. The
// longest marked phrase wins even if several titles share the first words.
func (b *indexedBook) omnibusName(names map[string]bool) string {
	if names[b.stem] {
		return b.stem
	}
	var match string
	end := 0
	for _, r := range b.workName {
		if end == len(b.stem) {
			break
		}
		if titleRune(r) {
			_, width := utf8.DecodeRuneInString(b.stem[end:])
			end += width
		} else if end >= 12 && unicode.IsSpace(r) && names[b.stem[:end]] {
			match = b.stem[:end]
		}
	}
	return match
}

type titleStats struct{ anchors, groups, links, common, short, omnibus, variants int }

type titleAnchor struct {
	name     string
	numbered bool
	short    bool
	phrase   bool
}

func (key titleAnchor) witnessedBy(b *indexedBook) bool {
	if key.phrase {
		return int(b.local.omnibus) == len(key.name) && strings.HasPrefix(b.stem, key.name)
	}
	return b.stem == key.name
}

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

// Each exact work chooses the longest recurring name. A separately
// published short title can also link directly to each of its branches.
// Store singleton postings inline and only allocate lists for shared names.
func localTitleEvidence(ctx context.Context, candidates map[string]*indexedBook) ([]workLink, titleStats) {
	var stats titleStats
	first := make(map[titleAnchor]*indexedBook, len(candidates))
	repeated := map[titleAnchor][]*indexedBook{}
	omnibus := map[string]map[string]bool{}
	post := func(key titleAnchor, b *indexedBook) {
		stats.anchors++
		if a := first[key]; a == nil {
			first[key] = b
		} else if repeated[key] == nil {
			repeated[key] = []*indexedBook{a, b}
		} else {
			repeated[key] = append(repeated[key], b)
		}
	}
	for _, b := range candidates {
		if ctx.Err() != nil {
			return nil, stats
		}
		for i := range int(b.local.count) {
			post(titleAnchor{name: b.localName(i), numbered: b.local.start != 0, short: i < int(b.local.short)}, b)
		}
		// Two explicit volume markers corroborate each other even
		// without a separately published main title.
		if n := b.local.marked; n != 0 {
			post(titleAnchor{name: b.stem[:n]}, b)
		}
		if n := b.local.omnibus; n != 0 {
			if omnibus[b.workCreator] == nil {
				omnibus[b.workCreator] = map[string]bool{}
			}
			omnibus[b.workCreator][b.stem[:n]] = true
		}
	}
	// Only examine ordinary word boundaries for authors with a marked
	// omnibus. They must not displace explicit volume or subtitle offsets.
	if len(omnibus) > 0 {
		for _, b := range candidates {
			if ctx.Err() != nil {
				return nil, stats
			}
			if names := omnibus[b.workCreator]; names != nil && b.local.count > 0 {
				if name := b.omnibusName(names); name != "" {
					post(titleAnchor{name: name, phrase: true}, b)
				}
			}
		}
	}
	type group struct {
		titleAnchor
		books []*indexedBook
	}
	var groups []group
	best := map[string]string{}
	roots := map[string]string{}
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
			if (key.short || key.phrase) && !slices.ContainsFunc(same, key.witnessedBy) {
				continue
			}
			groups = append(groups, group{key, same})
			names := best
			if key.short {
				names = roots
			}
			for _, b := range same {
				prev := names[b.workID]
				if len(key.name) > len(prev) {
					names[b.workID] = key.name
				}
			}
		}
	}
	var links []workLink
	for _, g := range groups {
		if ctx.Err() != nil {
			return nil, stats
		}
		names := best
		if g.short {
			names = roots
		}
		books := slices.DeleteFunc(g.books, func(b *indexedBook) bool { return names[b.workID] != g.name })
		if len(books) < 2 {
			continue
		}
		before := len(links)
		var eligible func(*indexedBook) bool
		if g.short || g.phrase {
			eligible = g.witnessedBy
		}
		links = linkWitnesses(links, books, eligible)
		if len(links) > before {
			stats.groups++
			if g.short {
				stats.short++
			} else if g.phrase {
				stats.omnibus++
			}
		}
	}
	before := len(links)
	links = variantEvidence(ctx, candidates, links)
	stats.variants = len(links) - before
	stats.links = len(links)
	return links, stats
}
