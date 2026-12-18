package catalog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	obs "hamango/internal/observability"
)

// Keep just the latest change per volume, including deletions. The generated
// rowid is higher than the previous maximum even on a conflict. No reader
// consumes or resets the log, so another connection can safely edit the shelf.
const tagChangesSchema = `CREATE TABLE IF NOT EXISTS tag_filter_changes (
 revision INTEGER PRIMARY KEY, book_id TEXT NOT NULL UNIQUE);`
const markChange = ` ON CONFLICT(book_id) DO UPDATE SET revision=excluded.revision;`
const tagChanges = tagChangesSchema + `
 CREATE TRIGGER IF NOT EXISTS tag_filter_add AFTER INSERT ON book_tags BEGIN
 INSERT INTO tag_filter_changes(book_id) VALUES(NEW.book_id)` + markChange + ` END;
 CREATE TRIGGER IF NOT EXISTS tag_filter_remove AFTER DELETE ON book_tags BEGIN
 INSERT INTO tag_filter_changes(book_id) VALUES(OLD.book_id)` + markChange + ` END;
 CREATE TRIGGER IF NOT EXISTS tag_filter_edit AFTER UPDATE ON book_tags BEGIN
 INSERT INTO tag_filter_changes(book_id) VALUES(OLD.book_id),(NEW.book_id)` + markChange + ` END;`
const shelfChanges = tagChangesSchema + `
 CREATE TRIGGER IF NOT EXISTS tag_filter_loose AFTER UPDATE OF loose ON shelf WHEN OLD.loose<>NEW.loose
 BEGIN INSERT INTO tag_filter_changes(book_id) VALUES(NEW.id)` + markChange + ` END;
 CREATE TRIGGER IF NOT EXISTS tag_filter_online AFTER INSERT ON shelf BEGIN
 INSERT INTO tag_filter_changes(book_id) VALUES(NEW.id)` + markChange + ` END;
 CREATE TRIGGER IF NOT EXISTS tag_filter_offline AFTER DELETE ON shelf BEGIN
 INSERT INTO tag_filter_changes(book_id) VALUES(OLD.id)` + markChange + ` END;
 CREATE TRIGGER IF NOT EXISTS tag_filter_move AFTER UPDATE OF id,library_id,series,title,volume_key ON shelf
 WHEN (OLD.id,OLD.library_id,OLD.series,OLD.title,OLD.volume_key) IS NOT (NEW.id,NEW.library_id,NEW.series,NEW.title,NEW.volume_key)
 BEGIN INSERT INTO tag_filter_changes(book_id) VALUES(OLD.id),(NEW.id)` + markChange + ` END;`

type tagBook struct {
	id, library, series, title string
	volume                     sql.NullString
	tags                       []string
	loose                      bool
}

// Match library_id,series,volumeOrder. SQLite still computes volumeSortKey.
func compareTagBooks(a, b *tagBook) int {
	if n := strings.Compare(a.library, b.library); n != 0 {
		return n
	}
	if n := strings.Compare(a.series, b.series); n != 0 {
		return n
	}
	if a.volume.Valid != b.volume.Valid {
		if a.volume.Valid {
			return -1
		}
		return 1
	}
	return cmp.Or(strings.Compare(a.volume.String, b.volume.String), strings.Compare(a.title, b.title), strings.Compare(a.id, b.id))
}

type tagIndex struct {
	revision     int64
	books        []*tagBook
	postings     map[string][]int
	payloadBytes int64
}

func (s *Tags) WarmTagIndex(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = s.filterIndex(ctx, tx)
	return err
}

const tagRevisionQuery = "SELECT coalesce(max(revision),0) FROM tag_filter_changes"

func (s *Tags) filterIndex(ctx context.Context, tx *sql.Tx) (*tagIndex, error) {
	var rev int64
	if err := tx.QueryRowContext(ctx, tagRevisionQuery).Scan(&rev); err != nil {
		return nil, err
	}
	old := s.filter.Load()
	if old != nil && old.revision == rev {
		return old, nil
	}
	started := time.Now()
	next := &tagIndex{revision: rev, postings: make(map[string][]int)}
	changed, err := next.load(ctx, tx, old, shelfQuery{})
	obs.Event(ctx, "index.tags", started, err, slog.Int64("revision", rev), slog.Bool("initial", old == nil), slog.Int("changed", changed), slog.Int("books", len(next.books)), slog.Int("tags", len(next.postings)))
	if err != nil {
		return nil, err
	}
	s.filter.CompareAndSwap(old, next)
	return next, nil
}

// Read only changed rows on refresh. The immutable snapshot is published
// after all rows have been read, never after a cancellation or partial query.
func (idx *tagIndex) load(ctx context.Context, tx *sql.Tx, old *tagIndex, subset shelfQuery) (int, error) {
	const columns = `library_id,series,title,` + volumeSortKey + `,coalesce(loose,0),
 (SELECT json_group_array(tag) FROM book_tags WHERE book_id=shelf.id)`
	query := "SELECT id," + columns + " FROM shelf"
	var args []any
	var changes map[string]*tagBook
	if subset.clause != "" {
		query = "SELECT id," + columns + subset.clause
		args = subset.args
	} else if old != nil {
		query = "SELECT c.book_id," + columns + " FROM tag_filter_changes c LEFT JOIN shelf ON shelf.id=c.book_id WHERE c.revision>?"
		args = []any{old.revision}
		changes = make(map[string]*tagBook)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	intern := make(map[string]string)
	changed := 0
	for rows.Next() {
		b := new(tagBook)
		var library, series, title sql.NullString
		var encoded []byte
		if err := rows.Scan(&b.id, &library, &series, &title, &b.volume, &b.loose, &encoded); err != nil {
			return changed, err
		}
		changed++
		if changes != nil {
			if !library.Valid {
				changes[b.id] = nil // Deleted from the shelf.
				continue
			}
			changes[b.id] = b
		}
		b.library, b.series, b.title = library.String, series.String, title.String
		if len(encoded) > 2 {
			if err := json.Unmarshal(encoded, &b.tags); err != nil {
				return changed, err
			}
			for i, name := range b.tags {
				if key, ok := intern[name]; ok {
					b.tags[i] = key
				} else {
					intern[name] = name
				}
			}
		}
		idx.books = append(idx.books, b)
	}
	if err := rows.Err(); err != nil {
		return changed, err
	}
	if old != nil {
		if changed <= 128 && changed == len(idx.books) && idx.updatePostings(old) {
			return changed, ctx.Err()
		}
		for _, b := range old.books {
			if next, changed := changes[b.id]; !changed {
				idx.books = append(idx.books, b)
			} else if next != nil && slices.Equal(next.tags, b.tags) {
				// Moving a book in shelf order leaves its shared labels intact.
				next.tags = b.tags
			}
		}
	}
	slices.SortFunc(idx.books, compareTagBooks)
	for i, b := range idx.books {
		if i%1024 == 0 && ctx.Err() != nil {
			return changed, ctx.Err()
		}
		idx.payloadBytes += b.payloadBytes()
		for _, tag := range b.tags {
			list := idx.postings[tag]
			next := append(list, i)
			idx.payloadBytes += tagPostingBytes(tag, next) - tagPostingBytes(tag, list)
			idx.postings[tag] = next
		}
	}
	return changed, ctx.Err()
}

// A tag edit keeps the shelf positions stable. Copy just the changed
// posting lists so readers of the old snapshot can finish undisturbed.
// Insertions, removals and new sort keys require assigning positions again.
func (idx *tagIndex) updatePostings(old *tagIndex) bool {
	changes := idx.books
	positions := make([]int, len(changes))
	for i, b := range changes {
		pos, exists := slices.BinarySearchFunc(old.books, b, compareTagBooks)
		if !exists {
			return false
		}
		positions[i] = pos
	}
	idx.books = slices.Clone(old.books)
	idx.postings = maps.Clone(old.postings)
	idx.payloadBytes = old.payloadBytes
	copied := make(map[string]bool)
	for i, b := range changes {
		pos := positions[i]
		before := old.books[pos]
		idx.books[pos] = b
		if slices.Equal(before.tags, b.tags) {
			b.tags = before.tags
			continue
		}
		idx.payloadBytes += b.payloadBytes() - before.payloadBytes()
		delta := make(map[string]bool, len(before.tags))
		for _, name := range before.tags {
			delta[name] = false
		}
		for _, name := range b.tags {
			if _, existed := delta[name]; existed {
				delete(delta, name)
			} else {
				delta[name] = true
			}
		}
		for name, add := range delta {
			list := idx.postings[name]
			idx.payloadBytes -= tagPostingBytes(name, list)
			if !copied[name] {
				list = slices.Clone(list)
				copied[name] = true
			}
			at, _ := slices.BinarySearch(list, pos)
			if add {
				list = slices.Insert(list, at, pos)
			} else {
				list = slices.Delete(list, at, at+1)
			}
			if len(list) == 0 {
				delete(idx.postings, name)
			} else {
				idx.postings[name] = list
				idx.payloadBytes += tagPostingBytes(name, list)
			}
		}
	}
	return true
}

type tagRange struct{ start, end int }

func (idx *tagIndex) scope(libraries []string, series string) []tagRange {
	var ranges []tagRange
	ordered := slices.Clone(libraries)
	slices.Sort(ordered)
	for _, library := range slices.Compact(ordered) {
		compare := func(i int) int {
			b := idx.books[i]
			if b.library != library || series == "" {
				return strings.Compare(b.library, library)
			}
			return strings.Compare(b.series, series)
		}
		lo := sort.Search(len(idx.books), func(i int) bool { return compare(i) >= 0 })
		hi := sort.Search(len(idx.books), func(i int) bool { return compare(i) > 0 })
		if lo == hi {
			continue
		}
		if n := len(ranges); n > 0 && ranges[n-1].end == lo {
			ranges[n-1].end = hi
		} else {
			ranges = append(ranges, tagRange{lo, hi})
		}
	}
	return ranges
}

func (r tagRange) members(list []int) []int {
	return list[sort.SearchInts(list, r.start):sort.SearchInts(list, r.end)]
}

// Use a byte per candidate for OR and exclusion. Include lists are applied
// in ascending size order so a missing or rare tag ends the search early.
func (idx *tagIndex) matching(ctx context.Context, tx *sql.Tx, q ShelfFilter) ([]int, error) {
	all, err := mappedTags(tx, q.Tags)
	if err != nil {
		return nil, err
	}
	some, err := mappedTags(tx, q.AnyTags)
	if err != nil {
		return nil, err
	}
	none, err := mappedTags(tx, q.ExcludedTags)
	if err != nil {
		return nil, err
	}
	if len(q.AnyTags) > 0 && len(some) == 0 {
		return nil, nil
	}
	slices.SortFunc(all, func(a, b string) int { return cmp.Compare(len(idx.postings[a]), len(idx.postings[b])) })
	if len(all) > 0 && len(idx.postings[all[0]]) == 0 {
		return nil, nil
	}
	ranges := idx.scope(q.Libraries, q.Series)
	var matches []int
	for _, r := range ranges {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var ids []int
		if len(all) > 0 {
			ids = slices.Clone(r.members(idx.postings[all[0]]))
			for _, tag := range all[1:] {
				if len(ids) == 0 {
					break
				}
				ids = intersectTags(ids, r.members(idx.postings[tag]))
			}
		} else {
			ids = make([]int, r.end-r.start)
			for i := range ids {
				ids[i] = i + r.start
			}
		}
		if len(ids) > 0 && (len(some) > 0 || len(none) > 0) {
			flags := make([]byte, r.end-r.start)
			for _, tag := range some {
				for _, i := range r.members(idx.postings[tag]) {
					flags[i-r.start] = 1
				}
			}
			for _, tag := range none {
				for _, i := range r.members(idx.postings[tag]) {
					flags[i-r.start] = 2
				}
			}
			var want byte
			if len(some) > 0 {
				want = 1
			}
			ids = slices.DeleteFunc(ids, func(i int) bool { return flags[i-r.start] != want })
		}
		if matches == nil {
			matches = ids
		} else {
			matches = append(matches, ids...)
		}
	}
	return matches, ctx.Err()
}

func intersectTags(ids, other []int) []int {
	out := ids[:0]
	for _, id := range ids {
		if len(other) > len(ids)*16 {
			other = other[sort.SearchInts(other, id):]
		} else {
			for len(other) > 0 && other[0] < id {
				other = other[1:]
			}
		}
		if len(other) == 0 {
			break
		}
		if other[0] == id {
			out = append(out, id)
			other = other[1:]
		}
	}
	return out
}

func (idx *tagIndex) ids(slots []int) string {
	ids := make([]string, len(slots))
	for i, n := range slots {
		ids[i] = idx.books[n].id
	}
	data, _ := json.Marshal(ids)
	return string(data)
}
