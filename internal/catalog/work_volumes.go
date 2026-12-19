package catalog

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A plain subtitle is not a series marker. A numbered release must
// corroborate it, even when the main name and author match exactly.
type serialKind uint8

const (
	subtitled serialKind = iota
	romanVolume
	periodVolume
	supplement
	episode
)

type serialTitle struct {
	name, key, subtitle string
	kind                serialKind
	printed             uint8 // Single Roman volume only, independent of catalog sort metadata.
}

var (
	periodSuffix  = regexp.MustCompile(`(?i)^(.+?) +([1-9][0-9]?)(st|nd|rd|th) +period$`)
	romanSuffix   = regexp.MustCompile(`([IVX]+|[Ⅰ-Ⅻ])(?: *[-~〜–—] *([IVX]+|[Ⅰ-Ⅻ]))?$`)
	volumeCaption = regexp.MustCompile(`^(.+?) *([-―–—~〜]) *([^-―–—~〜]+?) *([-―–—~〜]) *(.*)$`)
	profileAge    = regexp.MustCompile(`\([0-9]{1,2}\)$`)
)

func romanNumber(s string) int {
	if r, w := utf8.DecodeRuneInString(s); w == len(s) && r >= 'Ⅰ' && r <= 'Ⅻ' {
		return int(r-'Ⅰ') + 1
	}
	for i, token := range [...]string{"I", "II", "III", "IV", "V", "VI", "VII", "VIII", "IX", "X", "XI", "XII"} {
		if s == token {
			return i + 1
		}
	}
	return 0
}

// Only accept a complete token. Japanese titles may run directly into
// the number; an English word ending in I, V or X must stay intact.
func romanEnding(s string) (string, int, int) {
	m := romanSuffix.FindStringSubmatch(s)
	if m == nil {
		return s, 0, 0
	}
	prefix := strings.TrimSuffix(s, m[0])
	if r, _ := utf8.DecodeLastRuneInString(prefix); prefix != "" && r != ' ' && !titleCJK(r) {
		return s, 0, 0
	}
	n, end := romanNumber(m[1]), romanNumber(m[2])
	if n == 0 || m[2] != "" && end <= n {
		return s, 0, 0
	}
	return strings.TrimSpace(prefix), n, end
}

func ordinalSuffix(n int) string {
	if n < 11 || n > 13 {
		switch n % 10 {
		case 1:
			return "st"
		case 2:
			return "nd"
		case 3:
			return "rd"
		}
	}
	return "th"
}

func (b *indexedBook) serialTitle(title string) *serialTitle {
	if b.workCreator == "" || b.workName == "" || b.periodical {
		return nil
	}
	if strings.Contains(title, "第") {
		if s := b.episodeTitle(title); s != nil {
			return s
		}
	}
	if b.stem != b.key {
		return nil
	}
	var s serialTitle
	var n, end int
	switch {
	case strings.HasSuffix(b.key, "period"):
		m := periodSuffix.FindStringSubmatch(title)
		if m == nil {
			return nil
		}
		s.name, s.kind = m[1], periodVolume
		n, _ = strconv.Atoi(m[2])
		if !strings.EqualFold(m[3], ordinalSuffix(n)) {
			return nil
		}
	case strings.Contains(title, " - 特装版"):
		before, _, _ := strings.Cut(title, " - 特装版")
		s.name, n, end = romanEnding(before)
		if n == 0 || end != 0 {
			return nil
		}
		s.kind = supplement
	case strings.ContainsAny(title, "-―–—~〜"):
		caption, bonus, _ := strings.Cut(title, " + ")
		if bonus != "" && !strings.Contains(bonus, "特典") && !strings.Contains(bonus, "リーフレット") {
			return nil
		}
		m := volumeCaption.FindStringSubmatch(caption)
		if m == nil || m[2] != m[4] {
			return nil
		}
		s.name, n, end = romanEnding(m[1])
		if m[5] != "" {
			if n != 0 {
				return nil
			}
			var rest string
			rest, n, end = romanEnding(m[5])
			if rest != "" || n == 0 {
				return nil
			}
		}
		s.subtitle = recommendationKey(m[3])
		if utf8.RuneCountInString(s.subtitle) < 3 {
			return nil
		}
		if n != 0 {
			s.kind = romanVolume
		}
	default:
		return nil
	}
	s.key = recommendationKey(s.name)
	if !cjkName(s.key, 5) && (len(s.key) < 6 || strings.IndexFunc(s.key, func(r rune) bool { return r < 'a' || r > 'z' }) >= 0) {
		return nil
	}
	if n > 0 {
		last := ""
		if end != 0 {
			last = strconv.Itoa(end)
		} else if s.kind == romanVolume || s.kind == supplement {
			s.printed = uint8(n)
		}
		b.chapterOrder(strconv.Itoa(n), last)
	}
	return &s
}

func (b *indexedBook) episodeTitle(title string) *serialTitle {
	m := episodeChapter.FindStringSubmatch(title)
	if m == nil {
		return nil
	}
	base := recommendationKey(m[1])
	if !cjkName(base, 5) {
		return nil
	}
	// A profile in the episode subtitle can end in an age, e.g.
	// 第二話 601号室 春(33). Preserve explicit ranges and catalog numbers.
	if b.key == b.stem || profileAge.MatchString(title) {
		if order := volumeKey(b.number); order.Valid {
			b.workOrder = order.String
		} else {
			b.workOrder = volumeKey(chapterNumber(m[2])).String
			b.local.inferredOrder = true
		}
	}
	return &serialTitle{name: m[1], key: base, kind: episode}
}

// Use the first visible spelling of a corroborated series. An episode
// can clarify its own heading, but must not outrank an anthology in family.
func (b *indexedBook) serialHeading(visible []*indexedBook) string {
	s := b.serial
	if s == nil {
		return b.workName
	}
	for _, other := range visible {
		if other.workCreator != b.workCreator || other.workID == b.workID {
			continue
		}
		if s.kind == episode {
			if other.stem == s.key {
				return other.workName
			}
			continue
		}
		v := other.serial
		if v == nil || v.key != s.key || v.kind == episode {
			continue
		}
		if v.kind == romanVolume || v.kind == periodVolume || s.kind == romanVolume || s.kind == periodVolume {
			if compareVolume(b, other) < 0 {
				return s.name
			}
			return v.name
		}
	}
	return b.workName
}

// A compilation sometimes starts with two variants of the first cover.
// They are not independent evidence on their own. Require a named
// compilation, an abbreviated main title and two nearly exact matches
// in order, still rejecting duplicate scans of a single page.
func compilationOpening(a, b *indexedBook, x, y *workPrint) bool {
	if a.pages < b.pages {
		a, b = b, a
	}
	if b.serial == nil || b.serial.kind != subtitled || b.pages < 5 || a.pages <= 2*b.pages ||
		a.workCreator != b.workCreator || a.periodical || !strings.Contains(a.title, "合集") || !cjkName(a.stem, 4) {
		return false
	}
	_, tail, found := strings.Cut(a.title, a.workName)
	if !found || !strings.HasPrefix(strings.TrimSpace(tail), "合集") {
		return false
	}
	// Traditional Japanese and Chinese spellings of the same character.
	short := strings.ReplaceAll(a.stem, "姬", "姫")
	full := strings.ReplaceAll(b.serial.key, "姬", "姫")
	return len(short) < len(full) && strings.HasPrefix(full, short) && orderedOpenings(*x, *y, 4, 16)
}

// A volume may carry the number on either side of its subtitle. Retain
// the subtitle in the match key, including when a creator reuses a name.
// Only an unambiguous run can also identify an unqualified supplement
// or the subtitled first volume of a "2nd period" sequence.
func serialEvidence(links []workLink, books []*indexedBook) []workLink {
	captions := map[string][]*indexedBook{}
	var periods, extras []*indexedBook
	for _, b := range books {
		switch b.serial.kind {
		case periodVolume:
			periods = append(periods, b)
		case supplement:
			extras = append(extras, b)
		default:
			sub := b.serial.subtitle
			captions[sub] = append(captions[sub], b)
		}
	}
	for _, set := range captions {
		numbered := func(b *indexedBook) bool { return b.serial.kind == romanVolume }
		if !slices.ContainsFunc(set, numbered) {
			if len(captions) == 1 && len(periods) > 0 {
				periods = append(periods, set...)
			}
			continue
		}
		links = linkWitnesses(links, set, numbered)
		if len(captions) == 1 && len(extras) > 0 {
			byNumber := map[uint8][]*indexedBook{}
			for _, b := range append(set, extras...) {
				if n := b.serial.printed; n != 0 {
					byNumber[n] = append(byNumber[n], b)
				}
			}
			for _, same := range byNumber {
				links = linkWitnesses(links, same, numbered)
			}
		}
	}
	if len(periods) > 1 {
		links = linkWitnesses(links, periods, func(b *indexedBook) bool { return b.serial.kind == periodVolume })
	}
	return links
}
