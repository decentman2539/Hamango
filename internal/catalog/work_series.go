package catalog

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

// The catalog can stay unchanged while the matcher publishes aliases or
// editions. Publish a separate generation under the same lock as the lists.
func (idx *recommendationIndex) invalidateWorkLists() {
	idx.workLists = nil
	idx.workVersion++
}

func (s *Tags) WorkVersion() uint64 {
	if s == nil {
		return 0
	}
	idx := &s.recommendations
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.workVersion
}

// A directory or a shared artist alone never implies a work. Prefer credited
// artists, then groups, then the release prefix when credits are absent.
func (b *indexedBook) indexWork(title, prefix string) {
	b.workID, b.workName, b.workCreator = "", "", ""
	// A complete profile can open with any of its author's works. Never
	// use that opening as a link between otherwise unrelated publications.
	if b.profileArchive(title, prefix) {
		b.key, b.stem, b.pairs = "", "", nil
		return
	}
	// Placeholder names from personal archives and metadata tools cannot
	// identify a series. A named copy may still identify them by its pages.
	if b.placeholderTitle(prefix) {
		if !b.excludeWork {
			b.workID = "p" + b.id
		}
		b.key, b.stem, b.pairs = "", "", nil
		return
	}
	creator := prefix
	if b.periodical {
		creator = "periodical:"
	} else if len(b.creators) > 0 {
		creator = b.creators[0]
	} else if prefix != "" {
		// [Circle (Artist)] is common in untagged files. Match the same
		// artist/group namespaces as credits and translated tags.
		if open := strings.LastIndexByte(prefix, '('); open >= 0 && strings.HasSuffix(prefix, ")") {
			creator = "artist:" + strings.TrimSpace(prefix[open+1:len(prefix)-1])
		} else {
			creator = "group:" + prefix
		}
	}
	b.workCreator = creator
	if b.excludeWork {
		return
	}
	sum := sha256.Sum256([]byte(b.stem + "\x00" + creator))
	b.workID = "a" + base64.RawURLEncoding.EncodeToString(sum[:16])
	remaining := utf8.RuneCountInString(b.stem)
	for i, r := range title {
		if titleRune(r) {
			remaining--
			if remaining == 0 {
				end := i + utf8.RuneLen(r)
				for end < len(title) && (title[end] == ')' || title[end] == ']') {
					end++
				}
				b.workName = title[:end]
				break
			}
		}
	}
}

// An artist's collected works can have several year volumes of their
// own. Their opening pages do not identify the whole set with one story.
func (b *indexedBook) authorCollection() bool {
	name, ok := strings.CutSuffix(b.stem, "全集")
	if !ok || name == "" {
		return false
	}
	_, creator, _ := strings.Cut(b.workCreator, ":")
	return name == recommendationKey(creator)
}

func (b *indexedBook) profileArchive(title, prefix string) bool {
	if prefix == "pixiv" && profileSuffix.MatchString(title) ||
		(prefix == "artist" || prefix == "アーティスト") && !strings.ContainsAny(title, " \t　") {
		return true
	}
	// Untagged copies such as [Sky]/Sky.1 have no independent title.
	if len(b.series) > 2 && b.series[0] == '[' && b.series[len(b.series)-1] == ']' {
		name := b.series[1 : len(b.series)-1]
		if rest, ok := strings.CutPrefix(title, name); ok && len(rest) >= 2 && len(rest) <= 4 && rest[0] == '.' {
			return strings.Trim(rest[1:], "0123456789") == ""
		}
	}
	return false
}

func (b *indexedBook) placeholderTitle(prefix string) bool {
	switch b.stem {
	case "", "自用", "未命名", "无标题", "無標題", "untitled", "ehtagtranslationdatabasedependent",
		"pixiv", "pixivfanbox", "fanbox", "fantia", "patreon", "リクエスト", "イラスト集", "画集", "圖集", "图集", "作品集", "合集", "総集編", "总集篇", "まとめ":
		return true
	}
	nameOnly := strings.TrimRight(b.stem, "0123456789")
	if len(b.stem)-len(nameOnly) < 6 {
		nameOnly = b.stem
	}
	if prefix != "" && recommendationKey(prefix) == nameOnly {
		return true
	}
	for _, credit := range b.creators {
		_, name, _ := strings.Cut(credit, ":")
		if key := recommendationKey(name); key == nameOnly || key == b.stem {
			return true
		}
	}
	return false
}

// Prepare only the affected old and new buckets outside the publication lock.
// Keep all editions until access checks have selected a visible copy.
func (idx *recommendationIndex) changedWorks(books map[string]*indexedBook, rebuild bool) map[string][]*indexedBook {
	works := make(map[string][]*indexedBook)
	for id, b := range books {
		if !rebuild {
			if old := idx.books[id]; old != nil && old.workID != "" {
				if _, ok := works[old.workID]; !ok {
					works[old.workID] = nil
				}
			}
		}
		if b.workID != "" {
			works[b.workID] = append(works[b.workID], b)
		}
	}
	for id, group := range works {
		if !rebuild {
			for _, old := range idx.works[id] {
				if books[old.id] == nil {
					group = append(group, old)
				}
			}
		}
		slices.SortFunc(group, compareVolume)
		works[id] = group
	}
	return works
}

// ManualSeries preserves the order chosen by the curator. Unavailable members
// remain in this snapshot so a rescan can restore them without a list edit.
type ManualSeries struct {
	ID    string
	Books []string
}

func (s *Tags) SetManualSeries(groups []ManualSeries) {
	byBook := make(map[string][]ManualSeries)
	for _, group := range groups {
		group.Books = slices.Clone(group.Books)
		for _, id := range group.Books {
			byBook[id] = append(byBook[id], group)
		}
	}
	idx := &s.recommendations
	idx.mu.Lock()
	idx.manual = byBook
	idx.mu.Unlock()
}

// The largest visible copy leads each cluster. Require direct evidence
// against every member, so a compilation cannot bridge unrelated editions.
func (links editionLinks) cluster(books []*indexedBook) ([]*indexedBook, map[*indexedBook]*indexedBook) {
	// Resolve byte-identical editions after filtering for this account.
	// Only one visible copy needs to participate in the similarity graph.
	seen := map[string]*indexedBook{}
	var copies map[*indexedBook]*indexedBook
	hasLinks := false
	for _, b := range books {
		hasLinks = hasLinks || len(links[b]) > 0
		if b.digest == "" {
			continue
		}
		if a := seen[b.digest]; a != nil && a.sameFile(b) {
			if copies == nil {
				copies = map[*indexedBook]*indexedBook{}
			}
			copies[b] = a
		} else {
			seen[b.digest] = b
		}
	}
	if !hasLinks && copies == nil {
		return books, nil
	}
	order := slices.Clone(books)
	slices.SortFunc(order, func(a, b *indexedBook) int { return cmp.Or(cmp.Compare(b.bytes, a.bytes), cmp.Compare(a.id, b.id)) })
	heads := make(map[*indexedBook]*indexedBook)
	groups := make(map[*indexedBook][]*indexedBook)
	for _, b := range order {
		if copies[b] != nil || len(links[b]) == 0 {
			continue
		}
		var best *indexedBook
		for other := range links[b] {
			if heads[other] != other || best != nil && (other.bytes < best.bytes || other.bytes == best.bytes && other.id > best.id) {
				continue
			}
			if !slices.ContainsFunc(groups[other], func(m *indexedBook) bool { return !links[b][m] }) {
				best = other
			}
		}
		if best == nil {
			best = b
		}
		heads[b] = best
		groups[best] = append(groups[best], b)
	}
	for b, a := range copies {
		if heads[a] == nil {
			heads[a] = a
		}
		heads[b] = heads[a]
	}
	result := order[:0]
	for _, b := range books {
		if heads[b] == nil || heads[b] == b {
			result = append(result, b)
		}
	}
	return result, heads
}

func (a *indexedBook) sameFile(b *indexedBook) bool {
	return a.digest != "" && a.digest == b.digest && a.pages+a.ads.count() == b.pages+b.ads.count() && a.bytes == b.bytes
}

func compareVolume(a, b *indexedBook) int {
	return cmp.Or(cmp.Compare(a.workOrder, b.workOrder), cmp.Compare(a.id, b.id))
}

// Each edge needs two visible witnesses. Edited or withdrawn books invalidate
// their edges immediately, even while the next background pass is running.
type workLink struct{ from, to *indexedBook }
type family struct {
	id       string
	keys     map[string]bool
	books    []*indexedBook
	editions editionLinks
}

func (idx *recommendationIndex) family(id string, canRead func(string) bool) family {
	f := family{id: id, books: idx.works[id], editions: idx.editions}
	if len(idx.links[id]) == 0 {
		return f
	}
	f.keys = map[string]bool{id: true}
	queue := []string{id}
	// A standalone main title outranks a subtitle with more copies.
	// Only a current, readable pair can influence the heading.
	var members []*indexedBook
	best, bestMain := 0, false
	for i := 0; i < len(queue); i++ {
		key := queue[i]
		main := false
		for _, link := range idx.links[key] {
			a, b := link.from, link.to
			seen := f.keys[b.workID]
			if seen && (main || (b.local.short == 0 && b.branch == "")) {
				continue
			}
			if idx.books[a.id] != a || idx.books[b.id] != b || !canRead(a.library) || !canRead(b.library) {
				continue
			}
			main = main || b.hasShortTitle(a) || (a.stem != "" && a.workCreator == b.workCreator && b.branch == a.stem)
			if !seen {
				f.keys[b.workID] = true
				queue = append(queue, b.workID)
			}
		}
		if len(queue) == 1 {
			return f
		}
		count := 0
		for _, b := range idx.works[key] {
			if canRead(b.library) {
				members = append(members, b)
				if b.workName != "" {
					count++
				}
			}
		}
		if main && !bestMain || main == bestMain && (count > best || count == best && key < f.id) {
			best, bestMain = count, main
			f.id = key
		}
	}
	f.books = members
	slices.SortFunc(f.books, compareVolume)
	return f
}

// Only cluster copies visible to the current reader. Recommendation ranking
// and the editions endpoint must select exactly the same representative.
func (f family) visibleEditions(canRead func(string) bool) (visible, group []*indexedBook, head func(*indexedBook) *indexedBook) {
	visible = make([]*indexedBook, 0, len(f.books))
	for _, b := range f.books {
		if canRead(b.library) {
			visible = append(visible, b)
		}
	}
	group, heads := f.editions.cluster(visible)
	return visible, group, func(b *indexedBook) *indexedBook {
		if h := heads[b]; h != nil {
			return h
		}
		return b
	}
}

type BookEditions struct {
	ShelfPage
	Representative string `json:"representative"`
	CollectionID   string `json:"collectionId,omitempty"`
}

func (idx *recommendationIndex) editionPage(id string, canRead func(string) bool, offset, limit int) (BookEditions, []string, error) {
	src := idx.books[id]
	if src == nil || !canRead(src.library) {
		return BookEditions{}, nil, sql.ErrNoRows
	}
	f := idx.family(src.workID, canRead)
	visible, group, head := f.visibleEditions(canRead)
	lead := head(src)
	result := BookEditions{Representative: lead.id}
	if len(group) > 1 {
		result.CollectionID = f.id
	}
	ids := make([]string, 0, limit)
	add := func(b *indexedBook) {
		if result.Total >= offset && len(ids) < limit {
			ids = append(ids, b.id)
		}
		result.Total++
	}
	add(lead)
	for _, b := range visible {
		if b != lead && head(b) == lead {
			add(b)
		}
	}
	return result, ids, nil
}

func (s *Tags) Editions(ctx context.Context, lib *Library, id string, user int64, canRead func(string) bool, offset, limit int) (BookEditions, error) {
	if err := s.lockWorks(ctx, lib); err != nil {
		return BookEditions{}, err
	}
	result, ids, err := s.recommendations.editionPage(id, canRead, offset, limit)
	s.recommendations.mu.RUnlock()
	if err == nil {
		result.Items, err = s.SeriesCards(ctx, lib, ids, user, canRead)
	}
	return result, err
}

type WorkMembers struct {
	ShelfPage
	Tags     []string
	Editions int
}

// A label edit replaces its slice under the index lock. Retain the
// published slice itself, so a filter can run without holding that lock.
type workTerms struct {
	title  string
	labels []string
}

type workEntry struct {
	first, heading  *indexedBook
	name            string
	count, editions int
	terms           []workTerms
}

type workView struct {
	workEntry
	ids  []string
	tags collectionTags
}

// Aggregate only accessible copies, including the ones hidden by clustering.
func visibleWork(f family, canRead func(string) bool, offset, limit int, all bool) workView {
	var v workView
	visible := f.books
	for i, b := range f.books {
		if !canRead(b.library) {
			if len(visible) == len(f.books) {
				visible = make([]*indexedBook, i, len(f.books))
				copy(visible, f.books[:i])
			}
			continue
		}
		if v.heading == nil && b.workID == f.id {
			v.heading = b
		}
		if len(visible) != len(f.books) {
			visible = append(visible, b)
		}
	}
	if v.heading == nil || len(visible) < 2 {
		return workView{}
	}
	v.name = v.heading.serialHeading(visible)
	if name := v.heading.chapter; name != "" && slices.ContainsFunc(visible, func(b *indexedBook) bool {
		return b.chapter == name && b.workID != v.heading.workID && b.workCreator == v.heading.workCreator
	}) {
		v.name = name
	}
	heads, _ := f.editions.cluster(visible)
	if len(heads) < 2 {
		return workView{}
	}
	v.editions = len(visible)
	if limit == 0 {
		v.terms = make([]workTerms, len(visible))
		for i, b := range visible {
			v.terms[i] = workTerms{b.searchTitle, b.labels}
		}
	} else {
		v.tags = collectionTags{}
		for _, b := range visible {
			v.tags.add(b.labels, CollectionFilter{})
		}
	}
	if !all {
		visible = heads
	}
	v.count = len(visible)
	if v.count > 0 {
		v.first = visible[0]
	}
	for _, b := range visible[min(offset, v.count):min(offset+limit, v.count)] {
		v.ids = append(v.ids, b.id)
	}
	return v
}

// Nothing personal (progress, cards, etc.) belongs in the list cache.
// Recheck library scope, including libraries denied on creation.
type workList struct {
	access  map[string]bool
	entries []workEntry
}

func (list *workList) allows(canRead func(string) bool) bool {
	for library, allowed := range list.access {
		if canRead(library) != allowed {
			return false
		}
	}
	return true
}

// Pin a published index from the current library revision. A scan can
// complete between warming and acquiring the read lock. Retry in that case
// instead of looking up every volume while holding the library lock.
func (s *Tags) lockWorks(ctx context.Context, lib *Library) error {
	idx := &s.recommendations
	for {
		if err := s.WarmRecommendations(ctx, lib); err != nil {
			return err
		}
		lib.mu.RLock()
		idx.work.Lock()
		current := idx.library == lib && idx.revision == lib.bookRevision && idx.building == nil
		if current {
			idx.mu.RLock()
		}
		idx.work.Unlock()
		lib.mu.RUnlock()
		if current {
			return nil
		}
	}
}

func (s *Tags) listWorks(ctx context.Context, lib *Library, canRead func(string) bool) (*workList, error) {
	idx := &s.recommendations
	idx.listMu.Lock()
	defer idx.listMu.Unlock()
	if err := s.lockWorks(ctx, lib); err != nil {
		return nil, err
	}
	defer idx.mu.RUnlock()
	for _, cached := range idx.workLists {
		if cached.allows(canRead) {
			return cached, ctx.Err()
		}
	}
	list := &workList{access: map[string]bool{}, entries: make([]workEntry, 0, min(len(idx.works), len(idx.books)/2))}
	// Record every access decision that contributes to traversal, including
	// denied witnesses. If the same decisions hold, the same graph is visible.
	scope := func(id string) bool {
		allowed, known := list.access[id]
		if !known {
			allowed = canRead(id)
			list.access[id] = allowed
		}
		return allowed
	}
	seen := make(map[string]bool, len(idx.links))
	for id, group := range idx.works {
		if len(group) < 2 && len(idx.links[id]) == 0 || seen[id] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f := idx.family(id, scope)
		maps.Copy(seen, f.keys)
		v := visibleWork(f, scope, 0, 0, false)
		if v.editions > 1 {
			list.entries = append(list.entries, v.workEntry)
		}
	}
	slices.SortFunc(list.entries, func(a, b workEntry) int {
		return cmp.Or(cmp.Compare(a.heading.stem, b.heading.stem), cmp.Compare(a.heading.workID, b.heading.workID))
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(idx.workLists) == 4 {
		idx.workLists = slices.Delete(idx.workLists, 0, 1)
	}
	idx.workLists = append(idx.workLists, list)
	return list, nil
}

func (v *workEntry) matches(q CollectionFilter, term string) bool {
	if term != "" && !slices.ContainsFunc(v.terms, func(t workTerms) bool { return strings.Contains(t.title, term) }) {
		return false
	}
	return q.acceptsTags(func(tag string) bool {
		return slices.ContainsFunc(v.terms, func(t workTerms) bool { return slices.Contains(t.labels, tag) })
	})
}

func (s *Tags) WorkSeriesPage(ctx context.Context, lib *Library, canRead func(string) bool, query CollectionFilter, offset, limit int) ([]SeriesSummary, int, error) {
	list, err := s.listWorks(ctx, lib, canRead)
	if err != nil {
		return nil, 0, err
	}
	matches := list.entries
	total := len(matches)
	term := strings.ToLower(query.Query)
	if term == "" && !query.hasTags() {
		matches = matches[min(offset, total):min(offset+limit, total)]
	} else {
		matches = nil
		total = 0
		for i := range list.entries {
			if i%256 == 0 && ctx.Err() != nil {
				return nil, 0, ctx.Err()
			}
			v := &list.entries[i]
			if !v.matches(query, term) {
				continue
			}
			if total >= offset && len(matches) < limit {
				matches = append(matches, *v)
			}
			total++
		}
	}
	ids := make([]string, len(matches))
	for i, m := range matches {
		ids[i] = m.first.id
	}
	cards := lib.BookCards(ids, canRead)
	items := make([]SeriesSummary, 0, len(cards))
	for _, m := range matches {
		if len(cards) > 0 && cards[0].ID == m.first.id {
			items = append(items, SeriesSummary{ID: m.heading.workID, Name: m.name, Count: m.count, Editions: m.editions, Cover: cards[0]})
			cards = cards[1:]
		}
	}
	return items, total, nil
}

func (s *Tags) WorkSeriesMembers(ctx context.Context, lib *Library, id string, user int64, canRead func(string) bool, offset, limit int, all bool) (string, WorkMembers, error) {
	if err := s.lockWorks(ctx, lib); err != nil {
		return "", WorkMembers{}, err
	}
	idx := &s.recommendations
	v := visibleWork(idx.family(id, canRead), canRead, offset, limit, all)
	idx.mu.RUnlock()
	if v.editions < 2 {
		return "", WorkMembers{}, sql.ErrNoRows
	}
	cards, err := s.SeriesCards(ctx, lib, v.ids, user, canRead)
	return v.name, WorkMembers{
		ShelfPage: ShelfPage{Items: cards, Total: v.count},
		Tags:      v.tags.sorted(), Editions: v.editions,
	}, err
}
