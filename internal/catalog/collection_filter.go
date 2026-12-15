package catalog

import (
	"context"
	"slices"
	"strings"
)

type CollectionFilter struct {
	Query          string
	Tags, Excluded []string
}

func (s *Tags) CollectionSearch(query string, tags, excluded []string) (CollectionFilter, error) {
	include, err := mappedTags(s.db, tags)
	if err != nil {
		return CollectionFilter{}, err
	}
	exclude, err := mappedTags(s.db, excluded)
	return CollectionFilter{strings.TrimSpace(query), include, exclude}, err
}

func (q CollectionFilter) matchesName(name string) bool {
	return q.Query == "" || strings.Contains(strings.ToLower(name), strings.ToLower(q.Query))
}
func (q CollectionFilter) hasTags() bool { return len(q.Tags)+len(q.Excluded) > 0 }

type collectionTags map[string]bool

// Lists only need to remember requested labels. The detail view passes an
// empty filter to collect every label, including those on other editions.
func (t collectionTags) add(tags []string, filter CollectionFilter) {
	for _, tag := range tags {
		if !filter.hasTags() || slices.Contains(filter.Tags, tag) || slices.Contains(filter.Excluded, tag) {
			t[tag] = true
		}
	}
}
func (t collectionTags) sorted() []string {
	labels := make([]string, 0, len(t))
	for label := range t {
		labels = append(labels, label)
	}
	slices.Sort(labels)
	return labels
}
func (q CollectionFilter) matchesTags(t collectionTags) bool {
	return q.acceptsTags(func(tag string) bool { return t[tag] })
}

func (q CollectionFilter) acceptsTags(has func(string) bool) bool {
	for _, tag := range q.Tags {
		if !has(tag) {
			return false
		}
	}
	for _, tag := range q.Excluded {
		if has(tag) {
			return false
		}
	}
	return true
}

// Use only online, readable volumes, even when an administrator can edit stale references.
func (s *Tags) ManualTags(ctx context.Context, lib *Library, canRead func(string) bool, ids []string) ([]string, error) {
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		return nil, err
	}
	idx := &s.recommendations
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.memberTags(ids, canRead, CollectionFilter{}).sorted(), nil
}

func (idx *recommendationIndex) memberTags(ids []string, canRead func(string) bool, filter CollectionFilter) collectionTags {
	tags := collectionTags{}
	for _, id := range ids {
		if b := idx.books[id]; b != nil && canRead(b.library) {
			tags.add(b.labels, filter)
		}
	}
	return tags
}

// Folder members are already ordered by (library,series) in the tag snapshot.
func (s *Tags) FilterFolders(ctx context.Context, rows []Collection, canRead func(string) bool, q CollectionFilter, detail bool) ([]Collection, error) {
	if len(rows) == 0 {
		return rows, nil
	}
	var idx *tagIndex
	if detail || q.hasTags() {
		if err := s.WarmTagIndex(ctx); err != nil {
			return nil, err
		}
		idx = s.filter.Load()
	}
	wanted := q
	if detail {
		wanted = CollectionFilter{}
	}
	out := rows[:0]
	for _, row := range rows {
		if !q.matchesName(row.Name) {
			continue
		}
		if idx != nil {
			tags := collectionTags{}
			for _, ref := range row.Series {
				if !canRead(ref.LibraryID) {
					continue
				}
				for _, r := range idx.scope([]string{ref.LibraryID}, ref.Series) {
					for _, b := range idx.books[r.start:r.end] {
						tags.add(b.tags, wanted)
					}
				}
			}
			if !q.matchesTags(tags) {
				continue
			}
			if detail {
				row.Tags = tags.sorted()
			}
		}
		out = append(out, row)
	}
	return out, nil
}
