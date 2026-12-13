package catalog

import (
	"context"
	"slices"
	"strings"
	"sync"
)

type recommendationInput struct {
	id, library, title, writer, penciller, number string
}

type indexedBook struct {
	recommendationInput
	slot                  int
	key, stem             string
	volume                int
	pairs, creators, tags []string
}

func indexRecommendation(input recommendationInput, tags []string) *indexedBook {
	b := &indexedBook{recommendationInput: input, key: recommendationTitle(input.title)}
	b.stem, b.volume = titleStem(b.key)
	b.pairs = titlePairs(b.key)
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
	return b
}

// Pairs contain only title characters. Creator and tag keys always include
// their namespace, so all three can share the same postings.
type recommendationIndex struct {
	mu       sync.RWMutex
	library  *Library
	revision uint64
	books    map[string]*indexedBook
	postings map[string][]*indexedBook
	dirty    map[string]bool
}

func (idx *recommendationIndex) invalidate(id string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.books[id] != nil {
		idx.dirty[id] = true
	}
}

func (idx *recommendationIndex) replace(next *indexedBook) {
	id := next.id
	next.slot = len(idx.books)
	if old := idx.books[id]; old != nil {
		next.slot = old.slot
		for _, keys := range [][]string{old.pairs, old.creators, old.tags} {
			for _, k := range keys {
				list := idx.postings[k]
				if len(list) == 1 {
					delete(idx.postings, k)
					continue
				}
				i := slices.Index(list, old)
				list[i] = list[len(list)-1]
				list[len(list)-1] = nil
				idx.postings[k] = list[:len(list)-1]
			}
		}
	}
	idx.books[id] = next
	for _, keys := range [][]string{next.pairs, next.creators, next.tags} {
		for _, k := range keys {
			idx.postings[k] = append(idx.postings[k], next)
		}
	}
}

// While publishing a scan, compare just the fields used by the index. Copy
// changed inputs under the catalog lock, then release it before reading tags.
func (idx *recommendationIndex) changes(lib *Library) (uint64, []recommendationInput, []string) {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	var changed []recommendationInput
	if len(idx.books) == 0 {
		changed = make([]recommendationInput, 0, len(lib.books))
	}
	var removed []string
	add := func(b *Book) {
		in := recommendationInput{b.ID, b.LibraryID, b.Title, b.Writer, b.Penciller, b.Number}
		if old := idx.books[b.ID]; old == nil || old.recommendationInput != in || idx.dirty[b.ID] {
			changed = append(changed, in)
		}
	}
	if idx.revision != lib.bookRevision {
		for id := range idx.books {
			if _, ok := lib.byID[id]; !ok {
				removed = append(removed, id)
			}
		}
		for i := range lib.books {
			add(&lib.books[i])
		}
	} else {
		for id := range idx.dirty {
			if i, ok := lib.byID[id]; ok {
				add(&lib.books[i])
			}
		}
	}
	return lib.bookRevision, changed, removed
}

// WarmRecommendations is also the lazy path when a request arrives during
// startup. Only one builder runs, and warm lookups share a read lock.
func (s *Tags) WarmRecommendations(ctx context.Context, lib *Library) error {
	idx := &s.recommendations
	idx.mu.RLock()
	lib.mu.RLock()
	ready := idx.library == lib && idx.revision == lib.bookRevision && len(idx.dirty) == 0
	lib.mu.RUnlock()
	idx.mu.RUnlock()
	if ready {
		return ctx.Err()
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if idx.library != lib {
		idx.library = lib
		idx.revision = 0
		idx.books = make(map[string]*indexedBook)
		idx.postings = make(map[string][]*indexedBook)
		idx.dirty = make(map[string]bool)
	}
	revision, changed, removed := idx.changes(lib)
	// Bound the temporary strings and release the SQLite connection between batches.
	const batch = 1024
	for offset := 0; offset < len(changed); offset += batch {
		group := changed[offset:min(offset+batch, len(changed))]
		ids := make([]string, len(group))
		for i, in := range group {
			ids[i] = in.id
		}
		tags, err := s.VolumeTags(ctx, ids)
		if err != nil {
			return err
		}
		for _, in := range group {
			idx.replace(indexRecommendation(in, tags[in.id]))
		}
	}
	if len(removed) > 0 {
		// A library removal can drop thousands of entries from a popular
		// posting. Compact each list once instead of searching it per book.
		for _, id := range removed {
			delete(idx.books, id)
		}
		for k, list := range idx.postings {
			list = slices.DeleteFunc(list, func(b *indexedBook) bool { return idx.books[b.id] == nil })
			if len(list) == 0 {
				delete(idx.postings, k)
			} else {
				idx.postings[k] = list
			}
		}
		slot := 0
		for _, b := range idx.books {
			b.slot = slot
			slot++
		}
	}
	idx.revision = revision
	clear(idx.dirty)
	return nil
}
