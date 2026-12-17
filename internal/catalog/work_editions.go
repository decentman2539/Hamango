package catalog

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"math/bits"
	"slices"
	"sync/atomic"
	"time"

	obs "mangagopher/internal/observability"
)

// Keep direct evidence, not a global cluster id. Each reader can see a
// different subset of the editions, and an edit replaces the book pointer.
type editionLinks map[*indexedBook]map[*indexedBook]bool

func (links editionLinks) connect(a, b *indexedBook) {
	if links[a] == nil {
		links[a] = make(map[*indexedBook]bool)
	}
	if links[b] == nil {
		links[b] = make(map[*indexedBook]bool)
	}
	links[a][b], links[b][a] = true, true
}

// Ordered one-to-one matches tolerate inserted pages. Blank and repeated
// scans cannot contribute multiple votes, even across different offsets.
func distinctPages(pages []pagePrint, buf []pagePrint) []pagePrint {
	for _, x := range pages {
		if x != (pagePrint{}) && !slices.ContainsFunc(buf, func(prev pagePrint) bool { return distance(prev, x) < 28 }) {
			buf = append(buf, x)
		}
	}
	return buf
}

const maxSegment = 30

// The set bits mark columns where the LCS length increases. One word is
// enough for every segment. Stop as soon as even a perfect suffix would
// miss the threshold. Inputs have already been deduplicated per book.
func aligned(a, b []pagePrint, minimum int) int {
	if min(len(a), len(b)) < minimum {
		return 0
	}
	var row uint32
	score := 0
	for i := range a {
		var matches uint32
		// A match at column j needs enough room on both sides. Even if
		// every remaining page matches, later columns cannot reach minimum.
		end := min(len(b), len(b)-minimum+score+1)
		for j := max(0, i-(len(a)-minimum)); j < end; j++ {
			if pageDistance(&a[i], &b[j]) <= editionDistance {
				matches |= 1 << j
			}
		}
		union := row | matches
		row = union &^ (union - (row<<1 | 1))
		score = bits.OnesCount32(row)
		if len(a)-i-1+score < minimum {
			return 0
		}
	}
	return score
}

func orderedMatches(a, b []pagePrint) int {
	var left, right [maxSegment]pagePrint
	return aligned(distinctPages(a, left[:0]), distinctPages(b, right[:0]), 0)
}

type editionPair struct {
	a, b         *indexedBook
	head, tail   int
	lastA, lastB int
}

// Snapshot the families only. Sorting, enumerating length bands and all
// page comparisons happen after releasing the recommendation read lock.
func (idx *recommendationIndex) editionFamilies(ctx context.Context, revision uint64) [][]*indexedBook {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if idx.matchRevision != revision {
		return nil
	}
	var families [][]*indexedBook
	seen := map[string]bool{}
	for id, group := range idx.works {
		if ctx.Err() != nil {
			return nil
		}
		if seen[id] || len(group) < 2 && len(idx.links[id]) == 0 {
			continue
		}
		f := idx.family(id, func(string) bool { return true })
		maps.Copy(seen, f.keys)
		// If every copy is byte-identical, cluster already has an exact
		// answer for every access scope. Avoid all interior reads.
		if len(f.books) > 1 && !allExactCopies(f.books) {
			families = append(families, slices.Clone(f.books))
		}
	}
	return families
}

func allExactCopies(books []*indexedBook) bool {
	return !slices.ContainsFunc(books[1:], func(b *indexedBook) bool { return !books[0].sameFile(b) })
}

func plausible(a, b *indexedBook) bool {
	return a.pages >= 4 && b.pages-a.pages <= max(3, b.pages/4)
}

type editionSamples map[workWindow]*workPrint

func (s editionSamples) page(b *indexedBook, page int) (pagePrint, bool) {
	for offset := 0; offset < 5 && offset < page; offset++ {
		if p := s[workWindow{b, page - offset}]; p != nil {
			return p[offset], true
		}
	}
	return pagePrint{}, false
}

// Sorted lengths give a monotone upper bound for the possible partners.
// The same ranges drive sample requests and sequence preparation. A book
// near 20 pages may need both forms if it has short and long neighbours.
func editionRanges(books []*indexedBook, visit func(i, end int, whole, sides bool)) {
	end, shortEnd := 0, 0
	for i, b := range books {
		if b.pages < 4 {
			continue
		}
		end = max(end, i+1)
		for end < len(books) && plausible(b, books[end]) {
			end++
		}
		whole := i < shortEnd
		if b.pages <= 20 {
			shortEnd = end
			whole = whole || end > i+1
		}
		sides := b.pages > 20 && (end > i+1 || i > 0 && books[i-1].pages > 20 && plausible(books[i-1], b))
		if whole || sides {
			visit(i, end, whole, sides)
		}
	}
}

// All windows use the same persistent five-page blocks as alias matching.
func (s editionSamples) segment(b *indexedBook, first, count int) []pagePrint {
	var buf [maxSegment]pagePrint
	for i := 0; i < count; i += 5 {
		if p := s[workWindow{b, first + i}]; p != nil {
			copy(buf[i:], p[:])
		}
	}
	return buf[:count]
}

func (p editionPair) last(b *indexedBook) int {
	if b == p.a {
		return p.lastA
	}
	return p.lastB
}

func (s editionSamples) extended(p editionPair, tail bool) bool {
	edge := func(b *indexedBook, size int) []pagePrint {
		first := 1
		if tail {
			first = p.last(b) - size + 1
		}
		return s.segment(b, first, size)
	}
	a, b := edge(p.a, 10), edge(p.b, 10)
	left, right := edge(p.a, 20), edge(p.b, 20)
	if orderedMatches(a, right) >= 4 || orderedMatches(b, left) >= 4 {
		return true
	}
	// Repeated scenes can leave both endings short of four distinct
	// pages. Require agreement at the actual end as well as farther in.
	return tail && p.lastA < p.a.pages && p.lastB < p.b.pages &&
		orderedMatches(a, b) >= 2 && orderedMatches(left, right) >= 6
}

func (p editionPair) lengths() (int, int) {
	return min(p.lastA, p.lastB), max(p.lastA, p.lastB)
}

func (p editionPair) similarLength() bool {
	short, long := p.lengths()
	return long-short <= max(4, long/16)
}

// Identical end sequences can surround an entirely different chapter.
// Probe the center in that case. When the ends contain edits, stay near
// the reliable end to tolerate inserts farther into the chapter.
func (p editionPair) bodyStart(b *indexedBook) int {
	offset := (p.last(b) - 10) / 2
	// Small length differences can shift the middle by more than a
	// window when bonus pages are spread throughout a volume.
	short, long := p.lengths()
	delta := long - short
	if p.head == 10 && p.tail == 10 && (delta <= 4 || delta > min(20, max(4, long/16))) {
		return 1 + offset
	}
	offset = min(32, offset)
	if p.head < 4 || !p.similarLength() && p.tail <= p.head {
		return p.last(b) - 9 - offset
	}
	return 1 + offset
}

func (s editionSamples) sameContent(p editionPair) bool {
	a, b := p.a, p.b
	if p.head < 4 && !s.extended(p, false) || p.tail < 4 && !s.extended(p, true) {
		return false
	}
	body := func(book *indexedBook) []pagePrint {
		first := p.bodyStart(book)
		pages := s.segment(book, first, 10)
		// For short books never count a page already used by either end.
		return pages[max(0, 11-first):min(10, p.last(book)-9-first)]
	}
	if short, _ := p.lengths(); short < 30 {
		// One copy can have an extra opening page and one less closing page.
		// Verify each interior against the other copy's wider window.
		need := min(2, short-20)
		return orderedMatches(body(a), s.segment(b, p.bodyStart(b), 10)) >= need &&
			orderedMatches(body(b), s.segment(a, p.bodyStart(a), 10)) >= need
	}
	return orderedMatches(body(a), body(b)) >= 2
}

type editionEdges struct {
	head, tail, whole []pagePrint
	end, trim         int
}

func (s editionSamples) sequence(b *indexedBook, first, count int) []pagePrint {
	pages := s.segment(b, first, count)
	return distinctPages(pages, pages[:0])
}

// All candidates sharing an endpoint reuse its two distinct page sequences.
func (p *editionPair) promising(a, b editionEdges) bool {
	p.lastA, p.lastB = p.a.pages-a.trim, p.b.pages-b.trim
	p.head = aligned(a.head, b.head, 4)
	extend := min(p.lastA, p.lastB) >= 40 && p.similarLength()
	if p.head < 4 && !extend {
		return false
	}
	// Require ten matches in total. The extended opening check can
	// contribute four when the first ten pages were inconclusive.
	needed := max(4, 10-max(4, p.head))
	p.tail = aligned(a.tail, b.tail, needed)
	if min(p.head, p.tail) < 4 {
		return extend && max(p.head, p.tail) >= 6
	}
	return p.head+p.tail >= 10
}

// A block of end credits can hide the real ending or make unrelated endings
// look alike. Count exact prints once per family, never once per translation.
// Use only the two original tail windows so a warm pass sees the same inputs.
func (s editionSamples) trailingNotices(families [][]*indexedBook, stale func() bool) map[*indexedBook]int {
	const minFamilies = 4
	const minPages = 3
	if len(families) < minFamilies {
		return nil
	}
	type occurrence struct{ family, count int }
	type ending struct {
		book        *indexedBook
		first, last *workPrint
	}
	var endings []ending
	freq := make(map[pagePrint]occurrence, 20*len(families))
	var common [4]map[uint16][]pagePrint
	for i := range common {
		common[i] = make(map[uint16][]pagePrint)
	}
	for i, books := range families {
		if stale() {
			return nil
		}
		editionRanges(books, func(j, _ int, _, sides bool) {
			if !sides {
				return
			}
			b := books[j]
			first, last := s[workWindow{b, b.pages - 9}], s[workWindow{b, b.pages - 4}]
			if first == nil || last == nil {
				return
			}
			endings = append(endings, ending{b, first, last})
			for _, block := range []*workPrint{first, last} {
				for _, page := range block {
					if page == (pagePrint{}) {
						continue
					}
					hit := freq[page]
					if hit.family != i+1 && hit.count < minFamilies {
						freq[page] = occurrence{i + 1, hit.count + 1}
						if hit.count+1 == minFamilies {
							for k, key := range noticeKeys(page) {
								common[k][key] = append(common[k][key], page)
							}
						}
					}
				}
			}
		})
	}
	// Recompression can change a handful of bits. Only exact repeats
	// seed the index; a near match cannot make another page common.
	known := func(page pagePrint) bool {
		if page == (pagePrint{}) {
			return false
		}
		if freq[page].count >= minFamilies {
			return true
		}
		for k, key := range noticeKeys(page) {
			for _, other := range common[k][key] {
				if distance(page, other) <= 16 {
					return true
				}
			}
		}
		return false
	}
	trim := make(map[*indexedBook]int)
	for _, e := range endings {
		// Permit one edited insert in a run of at least three different
		// public pages. Never cross into the short-story comparison path.
		var seen [10]pagePrint
		n, cut := 0, 0
		for i := 0; i < 10; i++ {
			block := e.last
			if i >= 5 {
				block = e.first
			}
			page := block[4-i%5]
			if known(page) && !slices.ContainsFunc(seen[:n], func(other pagePrint) bool { return distance(page, other) < 28 }) {
				seen[n] = page
				n++
				if n >= minPages {
					cut = i + 1
				}
			}
			if i+1-n > 1 {
				break
			}
		}
		if cut > 0 && e.book.pages-cut > 20 {
			trim[e.book] = cut
		}
	}
	return trim
}

// Reuse only complete families with identical members. A split or a new
// bridge must reconsider both positive and negative matches. Keep the
// claimed windows so cleanup can still retire unrelated old excerpts.
type editionFamily struct {
	books   []*indexedBook
	samples []workWindow
	trim    map[*indexedBook]int
}

func (s *Tags) matchEditions(ctx context.Context, revision uint64, pass *workCache, used map[workWindow]bool, read windowReader, failed *atomic.Int64) (resultErr error) {
	started := time.Now()
	idx := &s.recommendations
	families := idx.editionFamilies(ctx, revision)
	windows := pass.windows
	reused, reusedLinks := 0, 0
	var total, pruned int64
	filtered, fallback := 0, 0
	generated, cached, matches, verified, adjusted := 0, 0, 0, 0, 0
	published := false
	failed.Store(0)
	defer func() {
		obs.Event(ctx, "index.work_editions", started, resultErr,
			slog.Uint64("revision", revision), slog.Int("families", len(families)),
			slog.Int("reused_families", reused), slog.Int("reused_matches", reusedLinks/2),
			slog.Int64("pairs", total), slog.Int64("pruned_pairs", pruned),
			slog.Int("filtered_families", filtered), slog.Int("filter_fallbacks", fallback),
			slog.Int("adjusted_tails", adjusted), slog.Int("verified", verified), slog.Int("cached", cached), slog.Int("generated", generated),
			slog.Int64("failed_pages", failed.Load()), slog.Int("matches", matches), slog.Bool("published", published))
	}()
	stale := func() bool { return idx.staleMatch(ctx, revision) }
	var queue []workWindow
	request := func(f *editionFamily, b *indexedBook, first, count int) {
		for i := 0; i < count; i += 5 {
			w := workWindow{b, first + i}
			claimed, excerpt := used[w]
			if claimed {
				continue
			}
			used[w] = true
			f.samples = append(f.samples, w)
			if excerpt {
				continue
			}
			if windows[w] != nil {
				cached++
			} else {
				queue = append(queue, w)
			}
		}
	}
	load := func() error {
		err := readWindows(queue, read, stale, func(w workWindow, p *workPrint) {
			windows[w] = p
			generated++
		})
		queue = queue[:0]
		return err
	}
	links := editionLinks{}
	next := make(map[*indexedBook]*editionFamily, len(families))
	seed := func(books []*indexedBook) *editionFamily {
		f := &editionFamily{books: books}
		editionRanges(books, func(i, end int, whole, sides bool) {
			b := books[i]
			if whole {
				request(f, b, 1, b.pages)
			}
			if sides {
				request(f, b, 1, 10)
				request(f, b, b.pages-9, 10)
			}
		})
		return f
	}
	unchanged := len(families) == len(pass.families)
	for _, books := range families {
		if stale() {
			return ctx.Err()
		}
		slices.SortFunc(books, func(a, b *indexedBook) int { return cmp.Or(cmp.Compare(a.pages, b.pages), cmp.Compare(a.id, b.id)) })
		f := pass.families[books[0]]
		if f == nil || !slices.Equal(f.books, books) {
			unchanged = false
			f = seed(books)
		}
		next[books[0]] = f
	}
	if err := load(); err != nil {
		return err
	}
	var trim map[*indexedBook]int
	if !unchanged {
		trim = windows.trailingNotices(families, stale)
	}
	var changed []*editionFamily
	for _, books := range families {
		if stale() {
			return ctx.Err()
		}
		f := next[books[0]]
		var cuts map[*indexedBook]int
		if unchanged {
			cuts = f.trim
		} else if len(trim) > 0 {
			for _, b := range books {
				if n := trim[b]; n != 0 {
					if cuts == nil {
						cuts = make(map[*indexedBook]int)
					}
					cuts[b] = n
				}
			}
		}
		adjusted += len(cuts)
		if f == pass.families[books[0]] {
			if maps.Equal(f.trim, cuts) {
				reused++
				for _, w := range f.samples {
					used[w] = true
				}
				for _, b := range books {
					if row := pass.editions[b]; row != nil {
						links[b] = row
						reusedLinks += len(row)
					}
				}
				continue
			}
			// A different family can push shared pages across the threshold.
			f = seed(books)
			next[books[0]] = f
		}
		f.trim = cuts
		for b, n := range cuts {
			request(f, b, b.pages-n-9, 10)
		}
		changed = append(changed, f)
	}
	if err := load(); err != nil {
		return err
	}
	var pending []editionPair
	verify := func() error {
		if err := load(); err != nil {
			return err
		}
		if stale() {
			return ctx.Err()
		}
		for _, p := range pending {
			verified++
			if windows.sameContent(p) {
				links.connect(p.a, p.b)
				matches++
			}
		}
		pending = pending[:0]
		return nil
	}
	for _, f := range changed {
		books := f.books
		edges := make([]editionEdges, len(books))
		var pairs int64
		editionRanges(books, func(i, end int, whole, sides bool) {
			b := books[i]
			edges[i].end = end
			pairs += int64(end - i - 1)
			if whole {
				edges[i].whole = windows.sequence(b, 1, b.pages)
			}
			if sides {
				edges[i].head = windows.sequence(b, 1, 10)
				edges[i].trim = f.trim[b]
				edges[i].tail = windows.sequence(b, b.pages-edges[i].trim-9, 10)
			}
		})
		total += pairs
		var candidates [][]int
		// Avoid the fixed cost of building buckets for small or sparse families.
		if pairs >= 256*int64(len(books)) {
			candidates = editionCandidates(books, edges, pairs, stale)
			if stale() {
				return ctx.Err()
			}
			if candidates == nil {
				fallback++
			} else {
				filtered++
			}
		}
		for i, a := range books {
			if stale() {
				return ctx.Err()
			}
			n := edges[i].end - i - 1
			if n <= 0 {
				continue
			}
			if candidates != nil {
				pruned += int64(n - len(candidates[i]))
				n = len(candidates[i])
			}
			for k := range n {
				j := i + 1 + k
				if candidates != nil {
					j = candidates[i][k]
				}
				b := books[j]
				p := editionPair{a: a, b: b}
				if a.pages <= 20 {
					verified++
					required := shortMinimum(b.pages)
					if aligned(edges[i].whole, edges[j].whole, required) >= required {
						links.connect(a, b)
						matches++
					}
					continue
				}
				if !p.promising(edges[i], edges[j]) {
					continue
				}
				for _, book := range []*indexedBook{a, b} {
					if p.head < 4 {
						request(f, book, 11, 10)
					} else if p.tail < 4 {
						request(f, book, p.last(book)-19, 10)
					}
					request(f, book, p.bodyStart(book), 10)
				}
				pending = append(pending, p)
				if len(pending) == 1024 {
					if err := verify(); err != nil {
						return err
					}
					if stale() {
						return ctx.Err()
					}
				}
			}
		}
	}
	if err := verify(); err != nil {
		return err
	}
	if stale() {
		return ctx.Err()
	}
	// Both phases have now claimed the samples they still need.
	for w := range windows {
		if _, keep := used[w]; w.first == 1 || keep {
			continue
		}
		if _, err := s.db.ExecContext(ctx, "DELETE FROM work_prints WHERE book_id=? AND first_page=?", w.book.id, w.first); err != nil {
			return err
		}
		delete(windows, w)
	}
	idx.mu.Lock()
	if idx.matchRevision == revision && ctx.Err() == nil {
		idx.editions = links
		pass.families, pass.editions = next, links
		idx.invalidateWorkLists()
		published = true
	}
	idx.mu.Unlock()
	return ctx.Err()
}
