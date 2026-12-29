package catalog

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"log/slog"
	"math/bits"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
	"hamango/internal/visual"
)

const workPrintSchema = `
 CREATE TABLE IF NOT EXISTS work_prints(
 book_id TEXT NOT NULL,first_page INTEGER NOT NULL,version TEXT NOT NULL,features BLOB NOT NULL,
 PRIMARY KEY(book_id,first_page)
 ) WITHOUT ROWID;`

type pagePrint [32]byte
type workPrint [5]pagePrint

const printSize = len(workPrint{}) * len(pagePrint{})

func decodePrint(raw []byte) workPrint {
	var p workPrint
	for i := range p {
		p[i] = pagePrint(raw[i*len(pagePrint{}):])
	}
	return p
}

// Preserve the expensive book-opening samples when adding interior windows.
func migrateWorkPrints(db *sql.DB) error {
	var current bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('work_prints') WHERE name='first_page')").Scan(&current); err != nil || current {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("ALTER TABLE work_prints RENAME TO opening_prints;" + workPrintSchema +
		"INSERT INTO work_prints SELECT book_id,1,version,features FROM opening_prints; DROP TABLE opening_prints;"); err != nil {
		return err
	}
	return tx.Commit()
}

func fingerprint(data []byte) (pagePrint, error) {
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return pagePrint{}, err
	}
	return fingerprintImage(img), nil
}

// Average luminance in equal-area cells. Only comparisons against the page
// mean are retained. This tolerates brightness changes and local overprinting.
func fingerprintImage(img image.Image) pagePrint {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if min(w, h) < 16 {
		return pagePrint{}
	}
	plane, stride := visual.Luminance(img)
	var values [256]int
	var mean int
	// Pixel x belongs to floor(x*16/w), so column i starts at ceil(i*w/16).
	// Round each cell's mean before averaging the 256 equally weighted cells.
	for y := range 16 {
		top, bottom := (y*h+15)/16, ((y+1)*h+15)/16
		for x := range 16 {
			left, right := (x*w+15)/16, ((x+1)*w+15)/16
			sum := 0
			for row := top; row < bottom; row++ {
				start := row * stride
				for _, v := range plane[start+left : start+right] {
					sum += int(v)
				}
			}
			v := sum / ((right - left) * (bottom - top))
			values[y*16+x] = v
			mean += v
		}
	}
	mean /= len(values)
	var out pagePrint
	variance, light := 0, 0
	for i, v := range values {
		variance += (v - mean) * (v - mean)
		if v > mean {
			out[i/8] |= 1 << (i % 8)
			light++
		}
	}
	// Skip blank scans, sparse credits and near-uniform separators.
	if variance < 256*10*10 || min(light, 256-light) < 28 {
		return pagePrint{}
	}
	return out
}

func distance(a, b pagePrint) int { return pageDistance(&a, &b) }

func pageDistance(a, b *pagePrint) int {
	return bits.OnesCount64(binary.LittleEndian.Uint64(a[:])^binary.LittleEndian.Uint64(b[:])) +
		bits.OnesCount64(binary.LittleEndian.Uint64(a[8:])^binary.LittleEndian.Uint64(b[8:])) +
		bits.OnesCount64(binary.LittleEndian.Uint64(a[16:])^binary.LittleEndian.Uint64(b[16:])) +
		bits.OnesCount64(binary.LittleEndian.Uint64(a[24:])^binary.LittleEndian.Uint64(b[24:]))
}

// Require two independent, ordered correspondences. Inserting a cover or a
// notice shifts the indices but repeating the same cover cannot cast two votes.
func samePages(a, b workPrint, budget int) bool {
	return orderedOpenings(a, b, budget, 48)
}

func orderedOpenings(a, b workPrint, budget, separation int) bool {
	for i, x := range a {
		if x == (pagePrint{}) {
			continue
		}
		for j, y := range b {
			if y == (pagePrint{}) {
				continue
			}
			d := distance(x, y)
			if d > 34 {
				continue
			}
			for _, u := range a[i+1:] {
				if u == (pagePrint{}) || distance(u, x) < separation {
					continue
				}
				for _, v := range b[j+1:] {
					if v == (pagePrint{}) || distance(v, y) < separation {
						continue
					}
					if e := distance(u, v); e <= 34 && d+e <= budget {
						return true
					}
				}
			}
		}
	}
	return false
}

// Retypeset editions can miss the strict two-page budget. Require four
// distinct, ordered matches at the edition threshold, similar lengths,
// and an unnumbered title differing by at most one character.
func variantOpening(a, b *indexedBook, x, y *workPrint) bool {
	if a.pages > b.pages {
		a, b = b, a
	}
	return b.pages-a.pages <= b.pages/10 && a.pages >= 5 &&
		a.workCreator != "" && a.workCreator == b.workCreator && !a.periodical && !b.periodical &&
		a.stem == a.key && b.stem == b.key && min(len(a.pairs), len(b.pairs)) >= 3 &&
		nearName(a.stem, b.stem) && orderedMatches(x[:], y[:]) >= 4
}

// WorkPreviews owns one sequential sample window. Implementations must
// yield the decoding budget between pages and release the archive on Close.
// DecodePage may call the JPEG decoder again after a corrupt cache hit.
type WorkPreviews interface {
	DecodePage(context.Context, int, func([]byte) error) error
	Close()
}

func previewPrint(ctx context.Context, pages WorkPreviews, n int) (p pagePrint, err error) {
	err = pages.DecodePage(ctx, n, func(data []byte) error {
		var decodeErr error
		p, decodeErr = fingerprint(data)
		return decodeErr
	})
	return
}

type workPreview func(Book, string) WorkPreviews

// The matcher is independent of foreground index refreshes. Only successful
// publications wake it, and a new publication supersedes a stale pass.
func (s *Tags) RunWorkMatching(ctx context.Context, lib *Library, preview workPreview) {
	idx := &s.recommendations
	wake := make(chan struct{}, 1)
	idx.mu.Lock()
	idx.matchWake = wake
	if idx.books != nil {
		wake <- struct{}{}
	}
	idx.mu.Unlock()
	defer func() { idx.mu.Lock(); idx.matchWake = nil; idx.mu.Unlock() }()
	var cache workCache
	var retry <-chan time.Time
	attempts := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
			attempts = 0
		case <-retry:
		}
		retry = nil
		err := s.matchWorks(ctx, lib, preview, &cache)
		if err == nil || ctx.Err() != nil {
			continue
		}
		// Page errors can be permanent. Stop after two delayed retries until a
		// new publication. Database failures keep backing off. New work wins.
		if errors.Is(err, errIncompleteSamples) && attempts >= 2 {
			continue
		}
		delay := min(5*time.Minute, 15*time.Second<<min(attempts, 5))
		attempts++
		retry = time.After(delay)
		obs.Warn(ctx, "index.work_retry", "scheduled", slog.Int("attempt", attempts), slog.Duration("delay", delay))
	}
}

var errIncompleteSamples = errors.New("incomplete work samples")

func (idx *recommendationIndex) workCandidates() (uint64, map[string][]*indexedBook, map[string]*indexedBook) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	groups := make(map[string][]*indexedBook)
	candidates := make(map[string]*indexedBook, len(idx.books))
	uncredited := false
	for _, b := range idx.books {
		if b.workID == "" {
			continue
		}
		candidates[b.id] = b
		uncredited = uncredited || len(b.creators) == 0
		groups[""] = append(groups[""], b)
		// Recommendation postings include excluded libraries. Only admit
		// creator witnesses from the same set as page and digest evidence.
		for _, key := range b.creators {
			if len(idx.postings[key]) >= 2 {
				groups[key] = append(groups[key], b)
			}
		}
	}
	if !uncredited {
		delete(groups, "")
	}
	return idx.matchRevision, groups, candidates
}

type workWindow struct {
	book  *indexedBook
	first int
}

func (s *Tags) loadPrints(ctx context.Context, candidates map[string]*indexedBook, windows map[workWindow]*workPrint) (map[string]*workPrint, error) {
	if len(candidates) == 0 {
		return map[string]*workPrint{}, nil
	}
	rows, err := s.reads.QueryContext(ctx, "SELECT book_id,first_page,version,features FROM work_prints")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]*workPrint, len(candidates))
	for rows.Next() {
		var id, version string
		var first int
		var raw sql.RawBytes
		if err := rows.Scan(&id, &first, &version, &raw); err != nil {
			return nil, err
		}
		b := candidates[id]
		if b == nil {
			continue
		}
		if first != 1 {
			windows[workWindow{b, first}] = nil
		}
		if version != printVersion(b) || len(raw) != printSize {
			continue
		}
		p := decodePrint(raw)
		if first == 1 {
			out[id] = &p
		} else {
			windows[workWindow{b, first}] = &p
		}
	}
	return out, rows.Err()
}

func printVersion(b *indexedBook) string {
	if b.ads != nil {
		return "body:" + b.ads.key + ":" + b.stamp
	}
	return "1:" + b.stamp
}

// Commit only after all workers in a batch have released their render slots.
// An interrupted pass leaves at most one small batch to repeat.
func (s *Tags) storePrints(ctx context.Context, batch []workWindow, prints []*workPrint) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO work_prints VALUES(?,?,?,?) ON CONFLICT(book_id,first_page)
 DO UPDATE SET version=excluded.version,features=excluded.features`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	var data [printSize]byte
	for i, w := range batch {
		p := prints[i]
		if p == nil {
			continue
		}
		for j := range p {
			copy(data[j*len(pagePrint{}):], p[j][:])
		}
		if _, err := stmt.ExecContext(ctx, w.book.id, w.first, printVersion(w.book), data[:]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Check all names in each creator posting, including those reached through
// another language. A team-only credit can join a named artist when the
// same title has a single artist in this team.
func titleEvidence(ctx context.Context, groups map[string][]*indexedBook) ([]workLink, map[workWindow][]*indexedBook) {
	var titles []workLink
	excerpts := make(map[workWindow][]*indexedBook)
	for creator, group := range groups {
		if ctx.Err() != nil {
			return nil, nil
		}
		if creator == "" {
			continue
		}
		// Most groups already share the primary credit used by indexWork.
		if !slices.ContainsFunc(group, func(b *indexedBook) bool {
			return strings.Contains(b.workOrder, "/") || b.creators[0] != group[0].creators[0]
		}) {
			continue
		}
		// The order also fixes the sample budget for very prolific creators.
		slices.SortFunc(group, func(a, b *indexedBook) int { return strings.Compare(a.id, b.id) })
		byName := make(map[string][]*indexedBook)
		singles := make(map[string][]*indexedBook)
		var ranges []*indexedBook
		for _, b := range group {
			// Issues already share a publication key. A contributor's
			// separately released story is not another issue or a volume.
			if b.stem == "" || b.periodical {
				continue
			}
			// Reprints must not exhaust the distinct work/library budget.
			same := byName[b.stem]
			if len(same) < 16 && !slices.ContainsFunc(same, func(a *indexedBook) bool {
				return a.workID == b.workID && a.library == b.library
			}) {
				byName[b.stem] = append(same, b)
			}
			if _, _, ok := strings.Cut(b.workOrder, "/"); ok {
				ranges = append(ranges, b)
			} else if !b.local.inferredOrder && b.pages >= 5 && len(singles[b.workOrder]) < 16 {
				// A leading year can order a series without being the last
				// volume of a compilation. Never decode pages on that hint.
				singles[b.workOrder] = append(singles[b.workOrder], b)
			}
		}
		for _, same := range byName {
			if len(same) < 2 {
				continue
			}
			if strings.HasPrefix(creator, "group:") {
				artist := ""
				conflict := false
				for _, b := range same {
					if name := b.creators[0]; strings.HasPrefix(name, "artist:") {
						if artist != "" && artist != name {
							conflict = true
							break
						}
						artist = name
					}
				}
				if conflict {
					continue
				}
			}
			// Keep direct evidence for each pair of readable libraries.
			for i, a := range same {
				for _, b := range same[:i] {
					if a.workID != b.workID {
						titles = append(titles, workLink{a, b})
					}
				}
			}
		}
		for _, b := range ranges {
			_, last, _ := strings.Cut(b.workOrder, "/")
			for _, a := range singles[last] {
				if a.stem == b.stem || b.pages-a.pages < 5 {
					continue
				}
				// The last standalone volume often starts this many pages
				// from the end. Check actual artwork before accepting it.
				w := workWindow{b, b.pages - a.pages + 1}
				if !slices.Contains(excerpts[w], a) {
					excerpts[w] = append(excerpts[w], a)
				}
			}
		}
	}
	// Bound actual decoding across all creator postings, including anthologies
	// with many contributors. Prefer offsets supported by similar titles.
	type probe struct {
		window workWindow
		score  int
	}
	byBook := make(map[*indexedBook][]probe)
	for w, singles := range excerpts {
		score := 0
		for _, a := range singles {
			score = max(score, sharedKeys(a.pairs, w.book.pairs))
		}
		byBook[w.book] = append(byBook[w.book], probe{w, score})
	}
	for _, probes := range byBook {
		if len(probes) <= 4 {
			continue
		}
		slices.SortFunc(probes, func(a, b probe) int {
			if a.score != b.score {
				return b.score - a.score
			}
			return a.window.first - b.window.first
		})
		for _, p := range probes[4:] {
			delete(excerpts, p.window)
		}
	}
	return titles, excerpts
}

// An exact file can have different titles and no usable opening artwork.
// One witness per library keeps the graph connected under permission filters
// even when the first copy belongs to a library the reader cannot access.
func exactEvidence(candidates map[string]*indexedBook) []workLink {
	first := make(map[string]*indexedBook, len(candidates))
	copies := map[string][]*indexedBook{}
	for _, b := range candidates {
		if b.digest == "" {
			continue
		}
		a := first[b.digest]
		if a == nil {
			first[b.digest] = b
			continue
		}
		if !a.sameFile(b) {
			continue
		}
		if copies[b.digest] == nil {
			copies[b.digest] = []*indexedBook{a}
		}
		copies[b.digest] = append(copies[b.digest], b)
	}
	var links []workLink
	for _, group := range copies {
		links = linkWitnesses(links, group, nil)
	}
	return links
}

// Keep a stable witness in every library that can prove the association.
// Digests and long names allow any member. A short name or a phrase needs
// a specific release, so a library without one cannot link its own books.
func linkWitnesses(links []workLink, group []*indexedBook, eligible func(*indexedBook) bool) []workLink {
	anchors := map[string]*indexedBook{}
	for _, b := range group {
		if eligible == nil || eligible(b) {
			if a := anchors[b.library]; a == nil || b.id < a.id {
				anchors[b.library] = b
			}
		}
	}
	for _, b := range group {
		local := anchors[b.library]
		if local != nil && local != b {
			if local.workID != b.workID {
				links = append(links, workLink{local, b})
			}
			continue
		}
		// Connect each pair of witnesses once. Without a local witness,
		// retain a direct link to each independently readable library.
		for _, a := range anchors {
			if a.workID != b.workID && (local == nil || a.id < b.id) {
				links = append(links, workLink{a, b})
			}
		}
	}
	return links
}

type windowReader struct {
	limit  func() int
	sample func(*indexedBook, int) (*workPrint, error)
	save   func([]workWindow, []*workPrint) error
}

func (idx *recommendationIndex) staleMatch(ctx context.Context, revision uint64) bool {
	if ctx.Err() != nil {
		return true
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return revision != idx.matchRevision
}

// Work in bounded batches. IndexPreviews additionally enforces the shared
// CPU and memory budgets and stops admitting work behind a foreground read.
func readWindows(queue []workWindow, read windowReader, stale func() bool, accept func(workWindow, *workPrint)) error {
	for len(queue) > 0 {
		n := min(len(queue), 128)
		batch := queue[:n]
		queue = queue[n:]
		if stale() {
			return nil
		}
		results := make([]*workPrint, len(batch))
		var failure atomic.Pointer[error]
		imageWorkers(len(batch), read.limit, func() bool { return failure.Load() != nil || stale() }, func(i int) {
			w := batch[i]
			p, err := read.sample(w.book, w.first)
			if err != nil {
				failure.CompareAndSwap(nil, &err)
				return
			}
			results[i] = p
		})
		if err := failure.Load(); err != nil {
			return *err
		}
		if read.save != nil {
			if err := read.save(batch, results); err != nil {
				return err
			}
		}
		for i, p := range results {
			if p != nil {
				accept(batch[i], p)
			}
		}
	}
	return nil
}

// Only the background matcher owns this cache. The graph is always rebuilt
// from current titles, credits and library witnesses. Ordinals in global
// refer to the entire candidate set sorted by ID, never to posting slots.
type workCache struct {
	heads    map[string]*workPrint
	windows  editionSamples
	global   [][2]uint32
	families map[*indexedBook]*editionFamily
	editions editionLinks
}

// Take the previous successful pass. A cancelled pass or partial read must
// start from SQLite next time, including any batches already committed.
func (c *workCache) take(candidates map[string]*indexedBook) workCache {
	old := *c
	*c = workCache{}
	if old.heads == nil || len(old.heads) != len(candidates) {
		return workCache{}
	}
	for w := range old.windows {
		if w.first != 1 {
			continue
		}
		b := candidates[w.book.id]
		if b == nil || b.stamp != w.book.stamp || (b.ads == w.book.ads && b.pages != w.book.pages) {
			return workCache{}
		}
		if b.ads != w.book.ads {
			// Re-sample this book only. The global bands reference its old opening.
			delete(old.heads, b.id)
			old.global = nil
		}
		if (len(b.creators) == 0) != (len(w.book.creators) == 0) {
			old.global = nil
		}
	}
	// Redirect sample keys only. The old family snapshots keep the
	// original pointers so any changed member forces a fresh comparison.
	for w, p := range old.windows {
		if b := candidates[w.book.id]; b != w.book {
			delete(old.windows, w)
			if b.ads != w.book.ads {
				// Keep the key for cleanup of unclaimed SQLite windows.
				p = nil
			}
			old.windows[workWindow{b, w.first}] = p
		}
	}
	return old
}

func (s *Tags) matchWorks(ctx context.Context, lib *Library, preview workPreview, cache *workCache) error {
	idx := &s.recommendations
	revision, groups, candidates := idx.workCandidates()
	pass := cache.take(candidates)
	var failed atomic.Int64
	var incomplete atomic.Bool
	var reusedPages atomic.Int64
	var samples imageBuild
	sampling := time.Now()
	defer func() {
		if samples.saved.Load() != 0 || samples.cacheErrors.Load() != 0 {
			obs.Event(ctx, "index.work_previews", sampling, ctx.Err(), slog.Int64("previews_saved", samples.saved.Load()), slog.Int64("preview_bytes", samples.bytes.Load()), slog.Int64("preview_errors", samples.cacheErrors.Load()))
		}
	}()
	sample := func(b *indexedBook, first int) (*workPrint, error) {
		release, err := lib.AcquireBackgroundBook(ctx, b.id)
		if err != nil {
			return nil, err
		}
		defer release()
		book, ok := lib.Lookup(b.id)
		if !ok || recommendationFields(&book) != b.recommendationInput {
			incomplete.Store(true)
			return nil, nil
		}
		start := time.Now()
		recordFailure := func(at time.Time, page int, err error) {
			if failed.Add(1) == 1 {
				obs.Event(ctx, "index.work_page", at, err, slog.String("book_id", b.id), slog.Int("page", page))
			}
		}
		stamp, err := book.CheckedStamp()
		if err != nil {
			incomplete.Store(true)
			recordFailure(start, b.ads.physical(first), err)
			return nil, nil
		}
		var p workPrint
		var pages WorkPreviews
		var indexed []pagePrint
		retry := false
		for i := 0; i < min(len(p), b.pages-first+1); i++ {
			// Body and extended samples can straddle a previously read
			// window. Only completed batches are visible to the workers.
			if first > 1 {
				if prev, ok := pass.windows.page(b, first+i); ok {
					p[i] = prev
					reusedPages.Add(1)
					continue
				}
			}
			// Look up the full body only once and only for a window not
			// already covered. Blank pages keep their zero-valued slot.
			if indexed == nil && pages == nil {
				indexed = lib.indexedPagePrints(book)
				if indexed == nil {
					pages = preview(book, stamp)
					defer pages.Close()
					if cache, ok := pages.(indexPreviewWriter); ok && lib.needsImagePages(book) {
						cache.RetainPreviews()
						defer func() {
							if ctx.Err() != nil || !lib.needsImagePages(book) {
								return
							}
							samples.flush(ctx, cache, b.id)
						}()
					}
				}
			}
			if indexed != nil {
				p[i] = indexed[first+i-1]
				reusedPages.Add(1)
				continue
			}
			pageStart := time.Now()
			physical := b.ads.physical(first + i)
			var err error
			p[i], err = previewPrint(ctx, pages, physical)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				// A malformed ZIP entry or a known decode limit remains bad
				// until this file changes. Keep the other four page votes.
				if !errors.Is(err, archive.ErrFullFrameLimit) && !errors.Is(err, archive.ErrIncompleteImage) && !errors.Is(err, zip.ErrFormat) && !errors.Is(err, zip.ErrChecksum) {
					retry = true
				}
				recordFailure(pageStart, physical, err)
			}
		}
		if _, err := book.CheckedStamp(); err != nil {
			retry = true
			recordFailure(start, b.ads.physical(first), err)
		}
		if retry {
			incomplete.Store(true)
			return nil, nil
		}
		return &p, nil
	}
	phase := "aliases"
	started := time.Now()
	last := started
	checked := 0
	read := windowReader{limit: lib.BackgroundLimit, sample: sample, save: func(batch []workWindow, prints []*workPrint) error {
		if err := s.storePrints(ctx, batch, prints); err != nil {
			return err
		}
		checked += len(batch)
		if time.Since(last) >= time.Minute {
			obs.Event(ctx, "index.work_progress", started, nil, slog.Uint64("revision", revision), slog.String("phase", phase), slog.Int("checked_windows", checked), slog.Int64("failed_pages", failed.Load()), slog.Int64("reused_pages", reusedPages.Load()))
			last = time.Now()
		}
		return nil
	}}
	used := make(map[workWindow]bool)
	if err := s.matchAliases(ctx, revision, groups, candidates, &pass, used, read, &failed); err != nil {
		return err
	}
	phase, started, checked = "editions", time.Now(), 0
	reusedPages.Store(0)
	last = started
	if err := s.matchEditions(ctx, revision, &pass, used, read, &failed); err != nil {
		return err
	}
	if incomplete.Load() && ctx.Err() == nil {
		return errIncompleteSamples
	}
	if !idx.staleMatch(ctx, revision) && len(pass.heads) == len(candidates) {
		*cache = pass
	}
	return ctx.Err()
}

func (s *Tags) matchAliases(ctx context.Context, revision uint64, groups map[string][]*indexedBook, candidates map[string]*indexedBook, pass *workCache, used map[workWindow]bool, read windowReader, failed *atomic.Int64) (resultErr error) {
	start := time.Now()
	idx := &s.recommendations
	cached, generated := 0, 0
	var stats aliasStats
	var local titleStats
	var titleTime time.Duration
	published := false
	excerptCached, excerptGenerated, excerptMatches := 0, 0, 0
	memoryHit, bandsHit := pass.heads != nil, pass.global != nil
	defer func() {
		obs.Event(ctx, "index.work_aliases", start, resultErr, slog.Uint64("revision", revision), slog.Int("candidates", len(candidates)),
			slog.Int("title_anchors", local.anchors), slog.Int("title_groups", local.groups), slog.Int("title_short_groups", local.short), slog.Int("title_omnibus_groups", local.omnibus),
			slog.Int("title_links", local.links), slog.Int("title_variant_links", local.variants), slog.Int("title_common", local.common), slog.Int64("title_ms", titleTime.Milliseconds()),
			slog.Int("compilation_openings", stats.compilationOpenings), slog.Int("variant_openings", stats.variantOpenings),
			slog.Bool("memory_hit", memoryHit), slog.Bool("bands_hit", bandsHit), slog.Int("cached", cached), slog.Int("generated", generated), slog.Int64("failed_pages", failed.Load()), slog.Int("excerpt_cached", excerptCached), slog.Int("excerpt_generated", excerptGenerated), slog.Int("excerpt_matches", excerptMatches), slog.Int("pairs", stats.pairs), slog.Int("notice_rejections", stats.rejected), slog.Int("periodical_rejections", stats.periodicals), slog.Int("links", stats.links), slog.Bool("published", published))
	}()
	if !memoryHit {
		if _, err := s.db.ExecContext(ctx, "DELETE FROM work_prints WHERE NOT EXISTS (SELECT 1 FROM shelf WHERE id=book_id)"); err != nil {
			return err
		}
		pass.windows = make(editionSamples)
		var err error
		pass.heads, err = s.loadPrints(ctx, candidates, pass.windows)
		if err != nil {
			return err
		}
	}
	prints, windows := pass.heads, pass.windows
	cached = len(prints)
	evidence, excerpts := titleEvidence(ctx, groups)
	titleStart := time.Now()
	extra, local := localTitleEvidence(ctx, candidates)
	titleTime = time.Since(titleStart)
	evidence = append(evidence, extra...)
	evidence = append(evidence, exactEvidence(candidates)...)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Presence keeps an excerpt alive. The value records whether an edition comparison also needs it.
	for w := range excerpts {
		used[w] = false
	}
	matchExcerpt := func(w workWindow, p *workPrint, singles []*indexedBook) {
		for _, a := range singles {
			if head := prints[a.id]; head != nil && samePages(*head, *p, 50) {
				evidence = append(evidence, workLink{a, w.book})
				excerptMatches++
			}
		}
	}
	// Keep existing interior matches visible during a long incremental import.
	for w, singles := range excerpts {
		if p := windows[w]; p != nil {
			excerptCached++
			matchExcerpt(w, p, singles)
			excerpts[w] = slices.DeleteFunc(singles, func(b *indexedBook) bool { return prints[b.id] != nil })
			if len(excerpts[w]) == 0 {
				delete(excerpts, w)
			}
		}
	}
	publish := func(final bool) {
		var cache *workCache
		if final {
			cache = pass
		}
		graph, summary := matchGroups(ctx, groups, prints, evidence, cache)
		stats = summary
		idx.mu.Lock()
		if revision == idx.matchRevision && ctx.Err() == nil {
			idx.links = graph
			idx.invalidateWorkLists()
			published = final
		}
		idx.mu.Unlock()
	}
	stale := func() bool { return idx.staleMatch(ctx, revision) }
	if (cached > 0 || len(evidence) > 0) && (cached < len(candidates) || len(excerpts) > 0) {
		publish(false)
	}
	// Exponentially spaced updates expose early matches during large initial imports.
	next := max(256, cached*2)
	var queue []workWindow
	for id, b := range candidates {
		if prints[id] == nil {
			queue = append(queue, workWindow{b, 1})
		}
	}
	if err := readWindows(queue, read, stale, func(w workWindow, p *workPrint) {
		prints[w.book.id] = p
		generated++
		if len(prints) >= next && len(prints) < len(candidates) {
			publish(false)
			next *= 2
		}
	}); err != nil {
		return err
	}
	if stale() {
		return ctx.Err()
	}
	queue = queue[:0]
	for w, singles := range excerpts {
		if p := windows[w]; p != nil {
			matchExcerpt(w, p, singles)
		} else {
			queue = append(queue, w)
		}
	}
	if err := readWindows(queue, read, stale, func(w workWindow, p *workPrint) {
		windows[w] = p
		excerptGenerated++
		matchExcerpt(w, p, excerpts[w])
	}); err != nil {
		return err
	}
	if stale() {
		return ctx.Err()
	}
	publish(true)
	for id, p := range prints {
		windows[workWindow{candidates[id], 1}] = p
	}
	return ctx.Err()
}

// Keys arrive in book order. Stable counting passes over just the fragment
// preserve the same tie-break as sorting the full 64-bit keys.
type bandSorter struct {
	tmp    []uint64
	counts []int
}

func (s *bandSorter) sort(keys []uint64, width int) {
	if len(keys) < 8192 {
		slices.Sort(keys)
		return
	}
	if s.counts == nil {
		s.counts = make([]int, 1<<16)
	}
	if cap(s.tmp) < len(keys) {
		s.tmp = make([]uint64, cap(keys))
	}
	pass := func(src, dst []uint64, shift int) {
		clear(s.counts)
		for _, key := range src {
			s.counts[uint16(key>>shift)]++
		}
		offset := 0
		for i, n := range s.counts {
			s.counts[i] = offset
			offset += n
		}
		for _, key := range src {
			k := uint16(key >> shift)
			dst[s.counts[k]] = key
			s.counts[k]++
		}
	}
	tmp := s.tmp[:len(keys)]
	pass(keys, tmp, 32)
	if width == 4 {
		pass(tmp, keys, 48)
	} else {
		copy(keys, tmp)
	}
}

// Compare one band at a time. Pack its value and book offset into a single
// sortable integer, reusing the same bounded scratch space for every band.
func bandPairs(ctx context.Context, group []*indexedBook, prints map[string]*workPrint, width int, visit func(a, b *indexedBook), cache *workCache) {
	// Re-evaluate title-dependent decisions even on a cache hit. In particular,
	// a pair skipped as the same work may be the only witness after a rename.
	if cache != nil && cache.global != nil {
		for i, pair := range cache.global {
			if i%1024 == 0 && ctx.Err() != nil {
				return
			}
			visit(group[pair[0]], group[pair[1]])
		}
		return
	}
	if cache != nil {
		cache.global = make([][2]uint32, 0, len(group))
	}
	pages := make([]*workPrint, len(group))
	for i, b := range group {
		pages[i] = prints[b.id]
	}
	var sorter bandSorter
	keys := make([]uint64, 0, len(group)*len(workPrint{}))
	// Overlap the wider global keys so a partial edit at a band edge cannot erase two neighbouring matches.
	for j := 0; j+width <= len(pagePrint{}); j += 2 {
		if ctx.Err() != nil {
			return
		}
		keys = keys[:0]
		for i, p := range pages {
			if p == nil {
				continue
			}
			for k := range p {
				part := uint32(binary.LittleEndian.Uint16(p[k][j:]))
				if part == 0 || part == 65535 {
					continue
				}
				if width == 4 {
					part = binary.LittleEndian.Uint32(p[k][j:])
				}
				keys = append(keys, uint64(part)<<32|uint64(i))
			}
		}
		sorter.sort(keys, width)
		keys = slices.Compact(keys)
		start := 0
		for i, key := range keys {
			if i%1024 == 0 && ctx.Err() != nil {
				return
			}
			if keys[start]>>32 != key>>32 {
				start = i
				continue
			}
			for _, prev := range keys[start:min(i, start+16)] {
				a, b := uint32(key), uint32(prev)
				if width == 4 && len(group[a].creators) > 0 && len(group[b].creators) > 0 {
					continue
				}
				if cache != nil {
					// Highly repetitive scans can produce many collisions. Bound
					// retained memory, never the comparisons performed.
					if len(cache.global) >= 32*len(group) {
						cache.global = nil
						cache = nil
					} else {
						cache.global = append(cache.global, [2]uint32{a, b})
					}
				}
				visit(group[a], group[b])
			}
		}
	}
}

// Notices can occur anywhere in the first five pages. Index four small
// projections of each ordered pair, then verify both full fingerprints.
// A band collision alone never removes a page.
type openingPair [2]pagePrint

// Sample one bit per row along four diagonals of the 16x16 grid.
// Contiguous strips commonly consist entirely of page margins.
func noticeKeys(p pagePrint) [4]uint16 {
	var keys [4]uint16
	for row := range 16 {
		line := binary.LittleEndian.Uint16(p[row*2:])
		for i := range keys {
			keys[i] |= ((line >> ((row*5 + i*4) & 15)) & 1) << row
		}
	}
	return keys
}

type noticeIndex struct {
	group   []*indexedBook
	pages   []*workPrint
	keys    []uint64
	checked map[*workPrint]workPrint
}

func newNoticeIndex(group []*indexedBook, prints map[string]*workPrint) *noticeIndex {
	n := &noticeIndex{
		group: group, pages: make([]*workPrint, len(group)),
		// Ten ordered pairs per five-page opening, four keys each.
		keys: make([]uint64, 0, len(group)*40), checked: make(map[*workPrint]workPrint),
	}
	for i, b := range group {
		p := prints[b.id]
		if p == nil {
			continue
		}
		n.pages[i] = p
		var keys [5][4]uint16
		for j, x := range p {
			keys[j] = noticeKeys(x)
		}
		for a, x := range p {
			if x == (pagePrint{}) {
				continue
			}
			for c := a + 1; c < len(p); c++ {
				if p[c] == (pagePrint{}) || distance(x, p[c]) < 48 {
					continue
				}
				// High 32 bits are the projection. The low 32 hold the
				// book index and five bits for the two page offsets.
				for k, key := range keys[a] {
					n.keys = append(n.keys, uint64(key)<<48|uint64(keys[c][k])<<32|uint64(i)<<5|uint64(a*5+c))
				}
			}
		}
	}
	var sorter bandSorter
	sorter.sort(n.keys, 4)
	return n
}

func (n *noticeIndex) common(pair openingPair) bool {
	var titles [4]string
	count := 0
	y := noticeKeys(pair[1])
	for k, x := range noticeKeys(pair[0]) {
		key := uint64(x)<<48 | uint64(y[k])<<32
		at, _ := slices.BinarySearch(n.keys, key)
		for _, ref := range n.keys[at:] {
			if ref>>32 != key>>32 {
				break
			}
			i, ij := uint32(ref)>>5, ref&31
			p := n.pages[i]
			if distance(pair[0], p[ij/5]) > 16 || distance(pair[1], p[ij%5]) > 16 {
				continue
			}
			stem := n.group[i].stem
			if slices.Contains(titles[:count], stem) {
				continue
			}
			titles[count] = stem
			count++
			if count == len(titles) {
				return true
			}
		}
	}
	return false
}

func (n *noticeIndex) content(p *workPrint) workPrint {
	if filtered, ok := n.checked[p]; ok {
		return filtered
	}
	filtered := *p
search:
	for i, x := range p {
		if x == (pagePrint{}) {
			continue
		}
		for j := i + 1; j < len(p); j++ {
			if p[j] != (pagePrint{}) && distance(x, p[j]) >= 48 && n.common(openingPair{x, p[j]}) {
				filtered[i], filtered[j] = pagePrint{}, pagePrint{}
				break search
			}
		}
	}
	n.checked[p] = filtered
	return filtered
}

type aliasStats struct {
	pairs, rejected, periodicals, links  int
	compilationOpenings, variantOpenings int
}

func matchGroups(ctx context.Context, groups map[string][]*indexedBook, prints map[string]*workPrint, evidence []workLink, cache *workCache) (map[string][]workLink, aliasStats) {
	links := map[string][]workLink{}
	type edge struct{ a, b, left, right string }
	linked := map[edge]bool{}
	connect := func(a, b *indexedBook) {
		if a.workID > b.workID {
			a, b = b, a
		}
		key := edge{a.workID, b.workID, a.library, b.library}
		if linked[key] {
			return
		}
		linked[key] = true
		links[a.workID] = append(links[a.workID], workLink{a, b})
		links[b.workID] = append(links[b.workID], workLink{b, a})
	}
	for _, pair := range evidence {
		connect(pair.from, pair.to)
	}
	var stats aliasStats
	for creator, group := range groups {
		if ctx.Err() != nil {
			return nil, aliasStats{}
		}
		// Stable representatives for heavily repeated artwork.
		slices.SortFunc(group, func(a, b *indexedBook) int { return strings.Compare(a.id, b.id) })
		var notices *noticeIndex
		visit := func(a, b *indexedBook) {
			if a.workID == b.workID || a.stem == "" && b.stem == "" {
				return
			}
			budget := 50
			if creator == "" {
				if len(a.creators) > 0 && len(b.creators) > 0 {
					return
				}
				if a.stem != b.stem {
					budget = 24
				}
			}
			if a.workID > b.workID {
				a, b = b, a
			}
			key := edge{a.workID, b.workID, a.library, b.library}
			if linked[key] {
				return
			}
			x, y := prints[a.id], prints[b.id]
			if x == nil || y == nil {
				return
			}
			stats.pairs++
			ordinary := samePages(*x, *y, budget)
			compilation := !ordinary && compilationOpening(a, b, x, y)
			variant := !ordinary && !compilation && variantOpening(a, b, x, y)
			if ordinary || compilation || variant {
				// A separately archived story may be the first pages of
				// an entire issue. Do not let it connect other stories.
				short, long := a, b
				if short.pages > long.pages {
					short, long = long, short
				}
				if long.pages > 2*short.pages && (long.stem == "" || long.authorCollection()) {
					// An artist dump often opens with one complete short work.
					stats.rejected++
					return
				}
				if long.periodical && !short.periodical && !plausible(short, long) {
					stats.periodicals++
					return
				}
				if len(group) >= 4 {
					if notices == nil {
						notices = newNoticeIndex(group, prints)
					}
					left, right := notices.content(x), notices.content(y)
					if (left != *x || right != *y) && !samePages(left, right, budget) {
						// A widely reprinted opening can be real artwork.
						// Require a substantial, independently similar title.
						shared := sharedKeys(a.pairs, b.pairs)
						if shared < 10 || titleSimilarity(a, b, shared) < .7 {
							stats.rejected++
							return
						}
					}
				}
				if compilation {
					stats.compilationOpenings++
				} else if variant {
					stats.variantOpenings++
				}
				connect(a, b)
			}
		}
		switch {
		case len(group) <= 64:
			for i, a := range group {
				for _, b := range group[:i] {
					visit(a, b)
				}
			}
		case creator == "":
			bandPairs(ctx, group, prints, 4, visit, cache)
		default:
			bandPairs(ctx, group, prints, 2, visit, nil)
		}
	}
	stats.links = len(linked)
	return links, stats
}
