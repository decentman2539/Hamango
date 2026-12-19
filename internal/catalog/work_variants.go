package catalog

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A branch needs the separately released main title. Do not interpret
// arbitrary spaces or e-mail addresses as a boundary.
func (b *indexedBook) branchName(title string) string {
	if b.workName == "" || b.periodical || b.workCreator == "" {
		return ""
	}
	if name := b.chapterBranch(title); name != "" {
		return name
	}
	// A bilingual release can outnumber copies of the standalone title.
	// Only use an already validated main title boundary before the alias.
	if base, _, ok := strings.Cut(b.workName, "|"); ok && b.local.start == 0 {
		name := recommendationKey(base)
		for i := int(b.local.short); i < int(b.local.count); i++ {
			if b.localName(i) == name {
				return name
			}
		}
	}
	if base, sub, ok := strings.Cut(b.workName, "@"); ok && sub != "" && !strings.ContainsAny(sub, "@/") {
		if name := recommendationKey(base); len(name) >= 6 && strings.ContainsFunc(name, unicode.IsLetter) && strings.ContainsFunc(name, unicode.IsNumber) {
			return name
		}
	}
	if base, sub, ok := strings.Cut(b.workName, " "); ok && base != "" && len(sub) > 6 && strings.EqualFold(sub[len(sub)-6:], " extra") {
		base = b.workName[:len(b.workName)-6]
		if name := recommendationKey(base); len(name) >= 12 {
			return name
		}
	}
	return ""
}

// Only a tagged character at the start of the title and a shared original
// allow a variable middle phrase. Retain the ending as part of the key.
func (b *indexedBook) characterTitle() string {
	name, rest, ok := strings.Cut(b.stem, "の")
	if !ok || utf8.RuneCountInString(name) < 3 || !slices.Contains(b.labels, "角色:"+name) {
		return ""
	}
	n := utf8.RuneCountInString(rest)
	if n < 5 || n > 7 {
		return ""
	}
	for _, tag := range b.labels {
		if strings.HasPrefix(tag, "原作:") && tag != "原作:原创" {
			_, last := utf8.DecodeLastRuneInString(rest)
			_, prev := utf8.DecodeLastRuneInString(rest[:len(rest)-last])
			return tag + "\x00" + name + "\x00" + rest[len(rest)-last-prev:]
		}
	}
	return ""
}

type releaseVolume struct {
	book   *indexedBook
	serial int
}

// A script switch with no overlapping volume has no common page to hash.
// Require a tagged series, two volumes on each side, consecutive numbering,
// a tight upload batch, and matching Japanese particle boundaries.
func releaseRun(links []workLink, run []releaseVolume) []workLink {
	if len(run) < 4 {
		return links
	}
	slices.SortFunc(run, func(a, b releaseVolume) int { return a.serial - b.serial })
	// Other standalone uploads in the same batch carry no sequence evidence.
	paired := make(map[string]bool)
	for _, v := range run {
		if v.book.volume > 1 {
			paired[v.book.workID] = true
		}
	}
	run = slices.DeleteFunc(run, func(v releaseVolume) bool { return !paired[v.book.workID] })
	for i := 3; i < len(run); i++ {
		part := run[i-3 : i+1]
		if part[3].serial-part[0].serial > 32 {
			continue
		}
		a, b, c, d := part[0].book, part[1].book, part[2].book, part[3].book
		if a.workID != b.workID || c.workID != d.workID || b.workID == c.workID || a.volume+1 != b.volume || b.volume+1 != c.volume || c.volume+1 != d.volume {
			continue
		}
		latin, jp := b.workName, c.stem
		if strings.ContainsFunc(latin, titleCJK) {
			latin, jp = c.workName, b.stem
		}
		if strings.ContainsFunc(latin, titleCJK) || !strings.ContainsFunc(jp, titleCJK) {
			continue
		}
		for _, pair := range [][2]string{{" to ", "と"}, {" no ", "の"}, {" wa ", "は"}, {" ni ", "に"}} {
			left, right, ok := strings.Cut(jp, pair[1])
			if ok && left != "" && right != "" && strings.Contains(strings.ToLower(latin), pair[0]) {
				links = append(links, workLink{b, c})
				break
			}
		}
	}
	return links
}

// Index only observed variants. For masks, check a single explicit missing
// rune at its actual position. Never generate arbitrary spelling edits.
func variantEvidence(ctx context.Context, candidates map[string]*indexedBook, links []workLink) []workLink {
	type key struct{ creator, name string }
	type mask struct {
		creator, name string
		at            int
	}
	branches := map[key][]*indexedBook{}
	chapters := map[key][]*indexedBook{}
	serials := map[key][]*indexedBook{}
	stories := map[key][]*indexedBook{}
	roles := map[key][]*indexedBook{}
	runs := map[key][]releaseVolume{}
	masked := map[mask][]*indexedBook{}
	positions := map[string][]int{}
	for _, b := range candidates {
		if ctx.Err() != nil {
			return links
		}
		if b.workCreator == "" || b.periodical || b.stem == "" {
			continue
		}
		if s := b.serial; s != nil {
			k := key{b.workCreator, s.key}
			if s.kind != episode {
				serials[k] = append(serials[k], b)
			} else if b.branch != s.key && b.stem != s.key {
				// Require a published main title without giving an extracted
				// episode precedence over its source anthology's heading.
				branches[k] = append(branches[k], b)
			}
		}
		if name := b.branch; name != "" {
			k := key{b.workCreator, name}
			branches[k] = append(branches[k], b)
			if b.chapter != "" {
				chapters[k] = append(chapters[k], b)
			}
			if b.storyTail != "" {
				tail := key{b.workCreator, b.storyTail}
				stories[tail] = append(stories[tail], b)
			}
		}
		if name := b.characterKey; name != "" {
			k := key{b.workCreator, name}
			roles[k] = append(roles[k], b)
		}
		if at := strings.IndexRune(b.workName, '●'); at > 0 && strings.Count(b.workName, "●") == 1 && b.local.start == 0 {
			pos := len(strings.Map(func(r rune) rune {
				if titleRune(r) {
					return r
				}
				return -1
			}, b.workName[:at]))
			for i := int(b.local.short); i < int(b.local.count); i++ {
				name := b.localName(i)
				if pos > 0 && pos < len(name) && len(name) >= 24 {
					k := mask{b.workCreator, name, pos}
					masked[k] = append(masked[k], b)
					if p := positions[b.workCreator]; !slices.Contains(p, pos) && len(p) < 17 {
						positions[b.workCreator] = append(p, pos)
					}
					break
				}
			}
		}
		if strings.HasPrefix(b.workCreator, "artist:") && strings.HasSuffix(b.title, "]") && b.taggedSeries && !strings.Contains(b.workOrder, "/") {
			if i := strings.LastIndexByte(b.title, '['); i > 0 && len(b.title)-i <= 11 {
				if n, err := strconv.Atoi(b.title[i+1 : len(b.title)-1]); err == nil && n >= 10000 {
					k := key{b.workCreator, b.library}
					runs[k] = append(runs[k], releaseVolume{b, n})
				}
			}
		}
	}
	for _, set := range chapters {
		links = linkWitnesses(links, set, nil)
	}
	for _, set := range serials {
		if len(set) >= 2 {
			links = serialEvidence(links, set)
		}
	}
	for _, set := range roles {
		if len(set) > 1 {
			links = linkWitnesses(links, set, nil)
		}
	}
	for _, run := range runs {
		links = releaseRun(links, run)
	}
	if len(branches) == 0 && len(masked) == 0 {
		return links
	}
	full := map[mask][]*indexedBook{}
	for _, b := range candidates {
		if ctx.Err() != nil {
			return links
		}
		k := key{b.workCreator, b.stem}
		if set := branches[k]; set != nil {
			branches[k] = append(set, b)
		}
		if len(stories) > 0 && b.storyTail == "" && b.stem != "" && !b.periodical {
			first, n := utf8.DecodeRuneInString(b.stem)
			tail := key{b.workCreator, b.stem[n:]}
			if set := stories[tail]; set != nil && titleCJK(first) {
				stories[tail] = append(set, b)
			}
		}
		if len(positions[b.workCreator]) == 0 || len(positions[b.workCreator]) > 16 || b.local.start != 0 || strings.ContainsRune(b.workName, '●') {
			continue
		}
		for i := int(b.local.short); i < int(b.local.count); i++ {
			name := b.localName(i)
			for _, at := range positions[b.workCreator] {
				if at >= len(name) || !utf8.RuneStart(name[at]) {
					continue
				}
				r, w := utf8.DecodeRuneInString(name[at:])
				if !titleCJK(r) {
					continue
				}
				m := mask{b.workCreator, name[:at] + name[at+w:], at}
				if masked[m] != nil {
					full[m] = append(full[m], b)
				}
			}
		}
	}
	for _, set := range stories {
		// Different sources using the same naming pattern are ambiguous.
		if slices.ContainsFunc(set, func(b *indexedBook) bool { return b.storyTail != "" && b.branch != set[0].branch }) {
			continue
		}
		links = linkWitnesses(links, set, func(b *indexedBook) bool { return b.storyTail != "" })
	}
	for k, set := range branches {
		links = linkWitnesses(links, set, func(b *indexedBook) bool { return b.stem == k.name })
	}
	for k, set := range full {
		r, _ := utf8.DecodeRuneInString(set[0].stem[k.at:])
		if slices.ContainsFunc(set, func(b *indexedBook) bool { x, _ := utf8.DecodeRuneInString(b.stem[k.at:]); return x != r }) {
			continue
		}
		links = linkWitnesses(links, append(set, masked[k]...), func(b *indexedBook) bool { return !strings.ContainsRune(b.workName, '●') })
	}
	return links
}
