package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

const markSchema = `
 CREATE TABLE IF NOT EXISTS book_marks (
 book_id TEXT NOT NULL, user_id INTEGER NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('favorite','later')),
 added INTEGER NOT NULL, PRIMARY KEY(book_id,user_id,kind)
 ) WITHOUT ROWID;
 CREATE INDEX IF NOT EXISTS marks_by_user ON book_marks(user_id,kind,added DESC,book_id);
 CREATE TABLE IF NOT EXISTS series_favorites (
 user_id INTEGER NOT NULL, library_id TEXT NOT NULL, target TEXT NOT NULL,
 added INTEGER NOT NULL, PRIMARY KEY(user_id,library_id,target)
 ) WITHOUT ROWID;
 CREATE INDEX IF NOT EXISTS series_favorites_by_time ON series_favorites(user_id,added DESC,library_id,target);`

type BookMarks struct {
	Favorite bool `json:"favorite"`
	Later    bool `json:"later"`
}

// BookMarks is called after checking the book's library access for the overview.
func (lib *Library) BookMarks(ctx context.Context, user int64, id string) (BookMarks, error) {
	var marks BookMarks
	err := lib.sourceReader.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE kind='favorite'),
 count(*) FILTER (WHERE kind='later') FROM book_marks WHERE book_id=? AND user_id=?`, id, user).
		Scan(&marks.Favorite, &marks.Later)
	return marks, err
}

// Page merges readable volumes and resolved series in descending save order.
// Only the requested page needs book metadata, covers and reading progress.
func (s PersonalShelf) Page(ctx context.Context, libraries []string, kind, only string, filter CollectionFilter, offset, limit int) ([]any, int, error) {
	items := make([]any, 0, limit)
	var series []FavoriteSeries
	if kind == "favorite" && only != "book" {
		var err error
		series, err = s.visibleSeries(ctx, filter)
		if err != nil {
			return nil, 0, err
		}
		if only == "series" {
			for _, item := range series[min(offset, len(series)):min(offset+limit, len(series))] {
				items = append(items, s.seriesCard(item))
			}
			return items, len(series), nil
		}
	}
	scope, args := libraryFilter(libraries)
	sel := shelfQuery{
		clause: " FROM book_marks m CROSS JOIN shelf ON shelf.id=m.book_id WHERE m.user_id=? AND m.kind=? AND " + scope,
		args:   append([]any{s.User, kind}, args...),
	}
	if term := strings.TrimSpace(filter.Query); term != "" {
		sel.clause += " AND instr(unicode_lower(shelf.title),?)>0"
		sel.args = append(sel.args, strings.ToLower(term))
	}
	for i, tags := range [][]string{filter.Tags, filter.Excluded} {
		for _, tag := range tags {
			sel.clause += " AND "
			if i == 1 {
				sel.clause += "NOT "
			}
			sel.clause += "EXISTS(SELECT 1 FROM book_tags WHERE book_id=shelf.id AND tag=?)"
			sel.args = append(sel.args, tag)
		}
	}
	tx, err := s.Library.sourceReader.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	q := ShelfFilter{UserID: s.User, IncludeProgress: true, Limit: limit, Offset: offset}
	const order = "m.added DESC,m.book_id"
	if len(series) == 0 {
		page, err := queryShelfPage(ctx, tx, q, sel, order)
		for _, b := range page.Items {
			items = append(items, b)
		}
		return items, page.Total, err
	}
	// At most len(series) books before the offset can move into the page.
	// Read only timestamps in that window from the mark index, then fetch
	// the contiguous slice of volumes belonging to this page.
	start := max(0, offset-len(series))
	rows, err := tx.QueryContext(ctx, "SELECT m.added"+sel.clause+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(sel.args, offset+limit-start, start)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	pos := start
	addSeries := func() {
		if pos < offset {
			q.Offset--
		} else {
			items = append(items, s.seriesCard(series[0]))
			q.Limit--
		}
		series = series[1:]
		pos++
	}
	totalSeries := len(series)
	for pos < offset+limit && rows.Next() {
		var stamp int64
		if err := rows.Scan(&stamp); err != nil {
			return nil, 0, err
		}
		for len(series) > 0 && series[0].added > stamp && pos < offset+limit {
			addSeries()
		}
		if pos >= offset && pos < offset+limit {
			items = append(items, nil)
		}
		pos++
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if err := rows.Close(); err != nil {
		return nil, 0, err
	}
	for len(series) > 0 && pos < offset+limit {
		addSeries()
	}
	books, err := queryShelfPage(ctx, tx, q, sel, order)
	if err != nil {
		return nil, 0, err
	}
	for i, item := range items {
		if item == nil {
			items[i] = books.Items[0]
			books.Items = books.Items[1:]
		}
	}
	return items, books.Total + totalSeries, nil
}

func (lib *Library) AddMarks(ctx context.Context, user int64, libraries []string, kind string, books []string) error {
	encoded, err := json.Marshal(books)
	if err != nil {
		return err
	}
	scope, args := libraryFilter(libraries)
	from := " FROM json_each(?) member CROSS JOIN shelf ON shelf.id=member.value WHERE " + scope
	args = append([]any{string(encoded)}, args...)
	tx, err := lib.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Start with a write so the permission-scoped shelf and all inserts use one
	// snapshot even if the scanner is publishing. Retries keep the original time.
	result, err := tx.ExecContext(ctx, "INSERT INTO book_marks(book_id,user_id,kind,added) SELECT shelf.id,?,?,?"+from+
		" ON CONFLICT(book_id,user_id,kind) DO NOTHING", append([]any{user, kind, time.Now().UnixNano()}, args...)...)
	if err != nil {
		return err
	}
	added, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if added != int64(len(books)) {
		// Distinguish duplicate marks from a missing or inaccessible member.
		var readable int
		if err := tx.QueryRowContext(ctx, "SELECT count(*)"+from, args...).Scan(&readable); err != nil {
			return err
		}
		if readable != len(books) {
			return sql.ErrNoRows
		}
	}
	return tx.Commit()
}

func (lib *Library) RemoveMark(ctx context.Context, user int64, kind, id string) error {
	_, err := lib.db.ExecContext(ctx, "DELETE FROM book_marks WHERE book_id=? AND user_id=? AND kind=?", id, user, kind)
	return err
}

func RemoveReaderMarks(tx *sql.Tx, id int64) error {
	if _, err := tx.Exec("DELETE FROM book_marks WHERE user_id=?", id); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM series_favorites WHERE user_id=?", id)
	return err
}
