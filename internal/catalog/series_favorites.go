package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Directory names are scoped to a library. Collection identifiers already
// carry their source (automatic, curated books or curated directories).
type SeriesTarget struct {
	ID     string     `json:"id,omitempty"`
	Folder *SeriesRef `json:"folder,omitempty"`
}

func (t SeriesTarget) key() (string, string) {
	if t.Folder != nil {
		return t.Folder.LibraryID, t.Folder.Series
	}
	return "", t.ID
}

type FavoriteSeries struct {
	SeriesTarget
	Name        string     `json:"name"`
	Count       int        `json:"count"`
	Editions    int        `json:"editions,omitempty"`
	Cover       *ShelfItem `json:"cover,omitempty"`
	CoverFolder *SeriesRef `json:"coverFolder,omitempty"`
	added       int64
	coverID     string
	aliases     []string
}

type PersonalShelf struct {
	Library     *Library
	Tags        *Tags
	Collections *Collections
	CanRead     func(string) bool
	User        int64
}

// Read marks in order, then resolve only their current visible members.
// Filtering and merging aliases must precede counting and pagination.
func (s PersonalShelf) visibleSeries(ctx context.Context, filter CollectionFilter) ([]FavoriteSeries, error) {
	rows, err := s.Library.sourceReader.QueryContext(ctx, "SELECT library_id,target,added FROM series_favorites WHERE user_id=? ORDER BY added DESC,library_id,target", s.User)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type mark struct {
		SeriesTarget
		added int64
	}
	var refs []mark
	for rows.Next() {
		var lib, target string
		var ref mark
		if err := rows.Scan(&lib, &target, &ref.added); err != nil {
			return nil, err
		}
		if lib != "" {
			ref.Folder = &SeriesRef{lib, target}
		} else {
			ref.ID = target
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	result := []FavoriteSeries{}

	seen := map[string]bool{}
	resolver := seriesResolver{PersonalShelf: s}
	for _, ref := range refs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if ref.ID != "" && seen[ref.ID] {
			continue
		}
		item, err := resolver.resolve(ctx, ref.SeriesTarget, filter)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		// Only merged collections have multiple IDs. Folder names are
		// library-scoped and can coincide with any collection ID.
		if len(item.aliases) > 1 {
			for _, id := range item.aliases {
				seen[id] = true
			}
		}
		item.added = ref.added
		item.aliases = nil
		result = append(result, item)
	}
	return result, nil
}

func (s PersonalShelf) seriesCard(item FavoriteSeries) FavoriteSeries {
	if item.coverID != "" {
		if cards := s.Library.BookCards([]string{item.coverID}, s.CanRead); len(cards) > 0 {
			item.Cover = &cards[0]
		}
	}
	return item
}

// List and toggle share resolution. Fetch directory / manual metadata at
// most once per request. No per-item database lookups on the list path.
type seriesResolver struct {
	PersonalShelf
	folders map[string]Collection
	manual  map[string]ReadList
	index   *tagIndex
	ready   bool
}

func (s *seriesResolver) resolve(ctx context.Context, t SeriesTarget, q CollectionFilter) (FavoriteSeries, error) {
	miss := FavoriteSeries{}
	item := FavoriteSeries{SeriesTarget: t}
	var folderRefs []SeriesRef
	switch {
	case t.Folder != nil:
		ref := *t.Folder
		if !s.CanRead(ref.LibraryID) || !s.Library.SeriesLookup()(ref) {
			return miss, sql.ErrNoRows
		}
		item.Name = ref.Series
		folderRefs = []SeriesRef{ref}
	case strings.HasPrefix(t.ID, "a"):
		idx := &s.Tags.recommendations
		if !s.ready {
			if err := s.Tags.lockWorks(ctx, s.Library); err != nil {
				return miss, err
			}
			s.ready = true
		} else {
			idx.mu.RLock()
		}
		defer idx.mu.RUnlock()
		f := idx.family(t.ID, s.CanRead)
		v := visibleWork(f, s.CanRead, 0, 0, false)
		if v.heading == nil || !v.workEntry.matches(q, strings.ToLower(q.Query)) {
			return miss, sql.ErrNoRows
		}
		item.ID, item.Name, item.Count, item.Editions, item.coverID = f.id, v.name, v.count, v.editions, v.first.id
		for id := range f.keys {
			item.aliases = append(item.aliases, id)
		}
	case strings.HasPrefix(t.ID, "m"):
		if s.manual == nil {
			s.manual = map[string]ReadList{}
			for _, row := range s.Collections.manualSnapshot() {
				s.manual[manualID(row.ID)] = row
			}
		}
		row, ok := s.manual[t.ID]
		if !ok || !q.matchesName(row.Name) {
			return miss, sql.ErrNoRows
		}
		count, ids := s.Library.visibleManual(row.Books, s.CanRead, 0, 1)
		if count == 0 {
			return miss, sql.ErrNoRows
		}
		if q.hasTags() {
			if !s.ready {
				if err := s.Tags.WarmRecommendations(ctx, s.Library); err != nil {
					return miss, err
				}
				s.ready = true
			}
			idx := &s.Tags.recommendations
			idx.mu.RLock()
			ok = q.matchesTags(idx.memberTags(row.Books, s.CanRead, q))
			idx.mu.RUnlock()
			if !ok {
				return miss, sql.ErrNoRows
			}
		}
		item.Name, item.Count, item.coverID = row.Name, count, ids[0]
	default:
		if s.folders == nil {
			rows, err := s.Collections.Matching(0)
			if err != nil {
				return miss, err
			}
			s.folders = map[string]Collection{}
			for _, row := range rows {
				s.folders[strconv.FormatInt(row.ID, 10)] = row
			}
		}
		row, ok := s.folders[t.ID]
		if !ok {
			return miss, sql.ErrNoRows
		}
		item.Name = row.Name
		known := s.Library.SeriesLookup()
		for _, ref := range row.Series {
			if s.CanRead(ref.LibraryID) && known(ref) {
				folderRefs = append(folderRefs, ref)
			}
		}
		if len(folderRefs) == 0 {
			return miss, sql.ErrNoRows
		}
		item.Count = len(folderRefs)
	}
	if len(folderRefs) > 0 {
		if !q.matchesName(item.Name) {
			return miss, sql.ErrNoRows
		}
		item.CoverFolder = &folderRefs[0]
		if s.index == nil {
			if err := s.Tags.WarmTagIndex(ctx); err != nil {
				return miss, err
			}
			s.index = s.Tags.filter.Load()
		}
		tags := collectionTags{}
		for _, ref := range folderRefs {
			for _, r := range s.index.scope([]string{ref.LibraryID}, ref.Series) {
				for _, b := range s.index.books[r.start:r.end] {
					if t.Folder != nil {
						if b.loose {
							continue
						}
						item.Count++
					}
					if q.hasTags() {
						tags.add(b.tags, q)
					}
				}
			}
		}
		if item.Count == 0 || !q.matchesTags(tags) {
			return miss, sql.ErrNoRows
		}
	}
	if len(item.aliases) == 0 {
		_, key := item.key()
		item.aliases = []string{key}
	}
	return item, nil
}

// A family can acquire a different preferred name after a scan. Match every
// readable key on read and removal, but store only its current representative.
func (s PersonalShelf) Favorite(ctx context.Context, t SeriesTarget, enabled *bool) (bool, error) {
	resolver := seriesResolver{PersonalShelf: s}
	item, err := resolver.resolve(ctx, t, CollectionFilter{})
	if err != nil {
		return false, err
	}
	lib, key := item.key()
	keys, err := json.Marshal(item.aliases)
	if err != nil {
		return false, err
	}
	const from = " FROM series_favorites WHERE user_id=? AND library_id=? AND target IN (SELECT value FROM json_each(?))"
	if enabled == nil {
		var found bool
		err = s.Library.sourceReader.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1"+from+")", s.User, lib, string(keys)).Scan(&found)
		return found, err
	}
	if !*enabled {
		_, err = s.Library.db.ExecContext(ctx, "DELETE"+from, s.User, lib, string(keys))
		return false, err
	}
	_, err = s.Library.db.ExecContext(ctx, "INSERT INTO series_favorites(user_id,library_id,target,added) SELECT ?,?,?,? WHERE NOT EXISTS(SELECT 1"+from+")", s.User, lib, key, time.Now().UnixNano(), s.User, lib, string(keys))
	return err == nil, err
}
