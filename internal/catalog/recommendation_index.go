package catalog

import (
	"context"
	"log/slog"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	obs "hamango/internal/observability"
)

type recommendationInput struct {
	id, library, series, title, writer, penciller, number, stamp, digest string
	ads                                                                  *pageMask
	pages                                                                int
	bytes                                                                int64
	excludeWork                                                          bool
}

type indexedBook struct {
	recommendationInput
	slot                                     int
	periodical, taggedSeries, sharedLabels   bool
	characterKey, branch, chapter, storyTail string
	key, stem, searchTitle                   string
	workID, workName, workOrder              string
	workCreator                              string
	local                                    titleFeatures
	serial                                   *serialTitle
	volume                                   int
	pairs, creators, tags, labels            []string
}

func (b *indexedBook) indexTitle() {
	title, prefix := splitRecommendationTitle(b.title)
	b.key = recommendationKey(title)
	b.stem, b.volume, b.workOrder = titleStem(title, b.key, b.number)
	b.periodical = b.indexPeriodical(title)
	b.pairs = titlePairs(b.key)
	b.indexWork(title, prefix)
	b.local = b.localTitle(title)
	b.taggedSeries = slices.Contains(b.labels, "其他:系列作品")
	b.chapter = b.chapterName(title)
	b.serial = b.serialTitle(title)
	b.characterKey = b.characterTitle()
	b.branch, b.storyTail = b.pairedStories()
	if b.branch == "" {
		b.branch = b.branchName(title)
	}
	b.searchTitle = strings.ToLower(b.title)
	if b.workName != "" && !strings.Contains(b.title, b.workName) {
		b.searchTitle += "\x00" + strings.ToLower(b.workName)
	}
}

func indexRecommendation(input recommendationInput, tags []string) *indexedBook {
	b := &indexedBook{recommendationInput: input, labels: tags}
	for _, field := range []string{input.writer, input.penciller} {
		for _, name := range strings.Split(field, ",") {
			if name = writerKey(name); name != "" {
				b.creators = append(b.creators, "artist:"+name)
			}
		}
	}
	for _, tag := range tags {
		sep := strings.IndexAny(tag, ":：")
		if sep < 0 {
			continue
		}
		name := writerKey(strings.TrimLeft(tag[sep:], ":："))
		if name == "" {
			continue
		}
		switch writerKey(tag[:sep]) {
		case "艺术家", "作者", "画师", "artist":
			b.creators = append(b.creators, "artist:"+name)
		case "团队", "社团", "group":
			b.creators = append(b.creators, "group:"+name)
		case "女性", "female":
			b.tags = append(b.tags, "female:"+name)
		case "男性", "male":
			b.tags = append(b.tags, "male:"+name)
		}
	}
	slices.Sort(b.creators)
	b.creators = slices.Compact(b.creators)
	slices.Sort(b.tags)
	b.tags = slices.Compact(b.tags)
	b.indexTitle()
	return b
}

// One builder prepares a batch from the published maps. Readers keep using
// those maps until the short publication step. Edits only touch the queue.
type recommendationIndex struct {
	mu            sync.RWMutex
	books         map[string]*indexedBook
	postings      map[string][]*indexedBook
	manual        map[string][]ManualSeries
	works         map[string][]*indexedBook
	payloadBytes  int64
	links         map[string][]workLink
	editions      editionLinks
	matchWake     chan struct{}
	matchRevision uint64
	workVersion   uint64
	listMu        sync.Mutex // serialize cold list builds before taking read locks
	workLists     []*workList

	work           sync.Mutex
	library        *Library
	revision       uint64
	dirty, loading map[string]bool // present = edited, true = tags must be reloaded
	building       chan struct{}
	wake           chan struct{}
}

func (idx *recommendationIndex) invalidate(id string) {
	idx.enqueue(id, true)
}

func (idx *recommendationIndex) enqueue(id string, reloadTags bool) {
	idx.work.Lock()
	defer idx.work.Unlock()
	if id != "" && (idx.library != nil || idx.building != nil) {
		if idx.dirty == nil {
			idx.dirty = make(map[string]bool)
		}
		idx.dirty[id] = idx.dirty[id] || reloadTags
	}
	select {
	case idx.wake <- struct{}{}:
	default:
	}
}

func recommendationFields(b *Book) recommendationInput {
	stamp := b.version.Stamp
	if stamp == "" {
		stamp = b.FileVersion()
	}
	return recommendationInput{b.ID, b.LibraryID, b.Series, b.Title, b.Writer, b.Penciller, b.Number, stamp, b.digest, b.ads, b.bodyCount(), b.Bytes, false}
}

// Compare only inputs used for ranking. The builder owns the maps for
// writing, so reading them needs no additional lock during preparation.
func (idx *recommendationIndex) changes(lib *Library, reset bool, dirty map[string]bool) (uint64, []recommendationInput, []*indexedBook, bool) {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	var changed []recommendationInput
	bulk := reset || len(dirty)*4 >= len(lib.books)
	if bulk {
		changed = make([]recommendationInput, 0, len(lib.books))
	}
	fields := func(b *Book) recommendationInput {
		in := recommendationFields(b)
		in.excludeWork = lib.excludedFromWorks[b.LibraryID]
		return in
	}
	add := func(b *Book) {
		in := fields(b)
		if old := idx.books[b.ID]; reset || old == nil || old.recommendationInput != in || dirty[b.ID] {
			changed = append(changed, in)
		}
	}
	if bulk || idx.revision != lib.bookRevision {
		for i := range lib.books {
			add(&lib.books[i])
		}
	} else {
		for id := range dirty {
			if i, ok := lib.byID[id]; ok {
				add(&lib.books[i])
			}
		}
	}
	// Any removal requires dense slots again. For a large replacement it is
	// cheaper to build new lists than to copy and patch the old ones.
	rebuild := reset || len(changed)*4 >= len(lib.books)
	if !rebuild && idx.revision != lib.bookRevision {
		for id := range idx.books {
			if _, ok := lib.byID[id]; !ok {
				rebuild = true
				break
			}
		}
	}
	var retained []*indexedBook
	if rebuild && !reset && len(changed) < len(lib.books) {
		retained = make([]*indexedBook, 0, len(lib.books)-len(changed))
		for i := range lib.books {
			b := &lib.books[i]
			if old := idx.books[b.ID]; old != nil && old.recommendationInput == fields(b) && !dirty[b.ID] {
				retained = append(retained, old)
			}
		}
	}
	return lib.bookRevision, changed, retained, rebuild
}

// Postings have separate namespaces for title pairs, creators, and tags.
func addPostings(lists map[string][]*indexedBook, b *indexedBook) int64 {
	var growth int64
	for _, keys := range [][]string{b.pairs, b.creators, b.tags} {
		for _, k := range keys {
			list := lists[k]
			next := append(list, b)
			growth += sliceBytes(next) - sliceBytes(list)
			lists[k] = next
		}
	}
	return growth
}

// Prepare replacement lists outside the publication lock. Each affected
// list is visited once, including tags shared by the entire catalog.
func (idx *recommendationIndex) publish(ctx context.Context, updates, retained []*indexedBook, rebuild bool) error {
	books := make(map[string]*indexedBook, len(updates)+len(retained))
	lists := make(map[string][]*indexedBook)
	// Non-credit label changes do not affect the identity used by the matcher.
	// Keep the book pointer and publish only its protected label fields.
	var labels []*indexedBook
	var payloadBytes int64
	rematch := rebuild
	if rebuild {
		// Keep consecutive records together in hot posting lists.
		add := func(b *indexedBook) {
			b.slot = len(books)
			books[b.id] = b
			payloadBytes += b.payloadBytes() + addPostings(lists, b)
		}
		for _, b := range updates {
			add(b)
		}
		for _, b := range retained {
			// The old slot is still in use by concurrent readers.
			copy := *b
			add(&copy)
		}
	} else {
		payloadBytes = idx.payloadBytes
		slot := len(idx.books)
		for _, b := range updates {
			books[b.id] = b
			old := idx.books[b.id]
			if old != nil {
				b.slot = old.slot
				if old.recommendationInput == b.recommendationInput && slices.Equal(old.creators, b.creators) &&
					old.characterKey == b.characterKey && old.taggedSeries == b.taggedSeries {
					labels = append(labels, b)
					books[b.id] = old
					payloadBytes += b.labelBytes() - old.labelBytes()
				} else {
					payloadBytes += b.payloadBytes() - old.payloadBytes()
				}
				for _, keys := range [][]string{old.pairs, old.creators, old.tags} {
					for _, k := range keys {
						lists[k] = nil
					}
				}
			} else {
				payloadBytes += b.payloadBytes()
				b.slot = slot
				slot++
			}
			if books[b.id] != old && (b.workID != "" || old != nil && old.workID != "") {
				rematch = true
			}
		}
		for k := range lists {
			old := idx.postings[k]
			kept := make([]*indexedBook, 0, len(old))
			for _, b := range old {
				if books[b.id] == nil {
					kept = append(kept, b)
				}
			}
			lists[k] = kept
			payloadBytes -= sliceBytes(old)
			if len(kept) > 0 {
				payloadBytes += sliceBytes(kept)
			}
		}
	}
	works := idx.changedWorks(books, rebuild)
	for id, group := range works {
		payloadBytes += sliceBytes(group)
		if !rebuild {
			payloadBytes -= sliceBytes(idx.works[id])
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if rebuild || len(works) > 0 {
		idx.invalidateWorkLists()
	}
	for _, b := range labels {
		old := idx.books[b.id]
		old.tags, old.labels, old.sharedLabels = b.tags, b.labels, b.sharedLabels
	}
	if rematch {
		idx.matchRevision++
		select {
		case idx.matchWake <- struct{}{}:
		default:
		}
	}
	if rebuild {
		idx.books, idx.postings = books, lists
		idx.works = works
	} else {
		if idx.works == nil {
			idx.works = make(map[string][]*indexedBook)
		}
		for id, group := range works {
			if len(group) == 0 {
				delete(idx.works, id)
			} else {
				idx.works[id] = group
			}
		}
		maps.Copy(idx.books, books)
		for k, list := range lists {
			if len(list) == 0 {
				delete(idx.postings, k)
			} else {
				idx.postings[k] = list
			}
		}
		for _, b := range updates {
			payloadBytes += addPostings(idx.postings, books[b.id])
		}
	}
	idx.payloadBytes = payloadBytes
	return nil
}

// Only immutable startup inputs are shared. Keep the original order for
// ranking ties and leave missing labels to the existing batched SQL lookup.
func indexSnapshot(ctx context.Context, inputs []recommendationInput, labels map[string][]string, out []*indexedBook) {
	workers := min(8, max(1, runtime.GOMAXPROCS(0)/2), (len(inputs)+1023)/1024)
	var wg sync.WaitGroup
	for worker := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			end := (worker + 1) * len(inputs) / workers
			for i := worker * len(inputs) / workers; i < end; i++ {
				if ctx.Err() != nil {
					return
				}
				if tags, ok := labels[inputs[i].id]; ok {
					out[i] = indexRecommendation(inputs[i], tags)
					out[i].sharedLabels = true
				}
			}
		}()
	}
	wg.Wait()
}

func (s *Tags) buildRecommendations(ctx context.Context, lib *Library, reset bool, dirty map[string]bool) (rev uint64, resultErr error) {
	started := time.Now()
	idx := &s.recommendations
	revision, changed, retained, rebuild := idx.changes(lib, reset, dirty)
	reused := 0
	defer func() {
		obs.Event(ctx, "index.recommendations", started, resultErr, slog.Uint64("revision", revision), slog.Bool("initial", reset), slog.Bool("rebuild", rebuild), slog.Int("changed", len(changed)), slog.Int("reused_tag_sets", reused), slog.Int("books", len(idx.books)), slog.Int("postings", len(idx.postings)))
	}()
	// The startup tag index already owns immutable, interned labels. Keep
	// this lookup only during initial construction. Missing books and stale
	// snapshots use the regular batched query below.
	var labels map[string][]string
	if snapshot := s.filter.Load(); reset && snapshot != nil {
		var tagRevision int64
		if err := s.db.QueryRowContext(ctx, tagRevisionQuery).Scan(&tagRevision); err != nil {
			return revision, err
		}
		if snapshot.revision == tagRevision {
			labels = make(map[string][]string, len(snapshot.books))
			for _, b := range snapshot.books {
				labels[b.id] = b.tags
			}
		}
	}
	const batch = 1024
	updates := make([]*indexedBook, len(changed))
	if len(labels) != 0 {
		indexSnapshot(ctx, changed, labels, updates)
	}
	for offset := 0; offset < len(changed); offset += batch {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		group := changed[offset:min(offset+batch, len(changed))]
		var ids []string
		for i, in := range group {
			if updates[offset+i] != nil {
				reused++
				continue
			}
			old := idx.books[in.id]
			if reset || old == nil || dirty[in.id] || old.writer != in.writer || old.penciller != in.penciller {
				if ids == nil {
					ids = make([]string, 0, len(group))
				}
				ids = append(ids, in.id)
				continue
			}
			// A volume or title edit doesn't change normalized creators and tags.
			b := *old
			b.recommendationInput = in
			if old.title != in.title || old.series != in.series || old.number != in.number || old.pages != in.pages || old.excludeWork != in.excludeWork {
				b.indexTitle()
			}
			updates[offset+i] = &b
		}
		if len(ids) == 0 {
			continue
		}
		tags, err := s.VolumeTags(ctx, ids)
		if err != nil {
			return 0, err
		}
		for i, in := range group {
			if updates[offset+i] == nil {
				updates[offset+i] = indexRecommendation(in, tags[in.id])
			}
		}
	}
	return revision, idx.publish(ctx, updates, retained, rebuild)
}
