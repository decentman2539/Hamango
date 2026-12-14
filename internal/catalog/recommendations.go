package catalog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"sync"
)

type Recommendation struct {
	ShelfItem
	Reason string `json:"reason"`
}

type relatedBook struct {
	*indexedBook
	reason   string
	distance int
	score    float64
	creators int
	overlap  float64
}

func compareRelated(a, b relatedBook) int {
	if a.score != b.score {
		return cmp.Compare(b.score, a.score)
	}
	if a.distance != b.distance {
		return cmp.Compare(a.distance, b.distance)
	}
	if a.creators != b.creators {
		return cmp.Compare(b.creators, a.creators)
	}
	if a.overlap != b.overlap {
		return cmp.Compare(b.overlap, a.overlap)
	}
	return cmp.Compare(a.id, b.id)
}

// Keep different numbered volumes even if their metadata uses the series
// title. A title alone isn't enough to merge books by unrelated creators.
func sameEdition(a, b *indexedBook) bool {
	return a == b || (a.key != "" && a.key == b.key && a.number == b.number && sharedKeys(a.creators, b.creators) > 0)
}

func sharedKeys(a, b []string) int {
	shared := 0
	for len(a) > 0 && len(b) > 0 {
		switch cmp.Compare(a[0], b[0]) {
		case -1:
			a = a[1:]
		case 1:
			b = b[1:]
		default:
			shared++
			a, b = a[1:], b[1:]
		}
	}
	return shared
}

func tagOverlap(a, b []string, shared int) float64 {
	if shared == 0 {
		return 0
	}
	return float64(shared) / float64(len(a)+len(b)-shared)
}

// Keep counters local to each reader. Only reset touched slots, so a rare
// title does not require clearing an entire library on each request.
type recommendationHits struct {
	counts []int
	seen   []*indexedBook
}

func (h *recommendationHits) reset() {
	for _, b := range h.seen {
		h.counts[b.slot] = 0
	}
	clear(h.seen)
	h.seen = h.seen[:0]
}

var hitPool = sync.Pool{New: func() any { return new(recommendationHits) }}

func (idx *recommendationIndex) rank(ctx context.Context, id string, canRead func(string) bool, limit int) ([]relatedBook, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	src := idx.books[id]
	if src == nil || !canRead(src.library) {
		return nil, sql.ErrNoRows
	}
	hits := hitPool.Get().(*recommendationHits)
	defer func() { hits.reset(); hitPool.Put(hits) }()
	if len(hits.counts) < len(idx.books) {
		hits.counts = make([]int, len(idx.books))
	}
	result := make([]relatedBook, 0, limit+1)
	for _, tier := range []struct {
		reason string
		keys   []string
	}{{"title", src.pairs}, {"creator", src.creators}, {"tags", src.tags}} {
		if len(result) == limit {
			break
		}
		start := len(result)
		hits.reset()
		for _, k := range tier.keys {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			for _, b := range idx.postings[k] {
				if hits.counts[b.slot] == 0 {
					hits.seen = append(hits.seen, b)
				}
				hits.counts[b.slot]++
			}
		}
		for i, b := range hits.seen {
			if i%1024 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			count := hits.counts[b.slot]
			if !canRead(b.library) || sameEdition(src, b) {
				continue
			}
			item := relatedBook{indexedBook: b, reason: tier.reason}
			switch tier.reason {
			case "title":
				item.score = titleSimilarity(src, b, count)
				if item.score == 0 {
					continue
				}
				if src.stem == b.stem {
					item.distance = max(src.volume, b.volume) - min(src.volume, b.volume)
				}
				item.creators = sharedKeys(src.creators, b.creators)
			case "creator":
				item.creators = count
			case "tags":
				item.score = tagOverlap(src.tags, b.tags, count)
				if count < 2 || item.score < .3 {
					continue
				}
			}
			if tier.reason != "tags" {
				item.overlap = tagOverlap(src.tags, b.tags, sharedKeys(src.tags, b.tags))
			}
			if len(result) == limit && compareRelated(item, result[limit-1]) >= 0 {
				continue
			}
			if previous := slices.IndexFunc(result, func(r relatedBook) bool { return sameEdition(r.indexedBook, b) }); previous >= 0 {
				if previous < start || compareRelated(item, result[previous]) >= 0 {
					continue
				}
				result = slices.Delete(result, previous, previous+1)
			}
			pos, _ := slices.BinarySearchFunc(result[start:], item, compareRelated)
			if start+pos < limit {
				result = slices.Insert(result, start+pos, item)
				if len(result) > limit {
					result = result[:limit]
				}
			}
		}
	}
	return result, ctx.Err()
}

// Recommendations ranks only visible volumes. Read progress is account-specific
// and fetched in one batch for the final cards, never stored in the shared index.
func (s *Tags) Recommendations(ctx context.Context, lib *Library, id string, user int64, canRead func(string) bool, limit int) ([]Recommendation, error) {
	book, ok := lib.Lookup(id)
	if !ok || !canRead(book.LibraryID) {
		return nil, sql.ErrNoRows
	}
	if err := s.ensureRecommendations(ctx, lib, recommendationFields(&book)); err != nil {
		return nil, err
	}
	ranked, err := s.recommendations.rank(ctx, id, canRead, limit)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(ranked))
	reasons := make(map[string]string, len(ranked))
	for i, r := range ranked {
		ids[i] = r.id
		reasons[r.id] = r.reason
	}
	cards := lib.BookCards(ids, canRead)
	result := make([]Recommendation, len(cards))
	if len(cards) == 0 {
		return result, nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reads.QueryContext(ctx, "SELECT id FROM shelf WHERE "+completedVolume+" AND id IN (SELECT value FROM json_each(?))", user, string(encoded))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	completed := map[string]bool{}
	for rows.Next() {
		var bookID string
		if err := rows.Scan(&bookID); err != nil {
			return nil, err
		}
		completed[bookID] = true
	}
	for i, c := range cards {
		c.Completed = completed[c.ID]
		result[i] = Recommendation{c, reasons[c.ID]}
	}
	return result, rows.Err()
}
