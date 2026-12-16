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

// MarkedBooks keeps offline marks but only counts and pages currently readable books.
func (lib *Library) MarkedBooks(ctx context.Context, user int64, libraries []string, kind, search string, page int) (ShelfPage, error) {
	scope, args := libraryFilter(libraries)
	selection := shelfQuery{
		clause: " FROM book_marks m CROSS JOIN shelf ON shelf.id=m.book_id WHERE m.user_id=? AND m.kind=? AND " + scope,
		args:   append([]any{user, kind}, args...),
	}
	if term := strings.TrimSpace(search); term != "" {
		selection.clause += " AND instr(unicode_lower(shelf.title),?)>0"
		selection.args = append(selection.args, strings.ToLower(term))
	}
	tx, err := lib.sourceReader.BeginTx(ctx, nil)
	if err != nil {
		return ShelfPage{}, err
	}
	defer tx.Rollback()
	const size = 24
	q := ShelfFilter{UserID: user, IncludeProgress: true, Limit: size, Offset: (page - 1) * size}
	return queryShelfPage(ctx, tx, q, selection, "m.added DESC,m.book_id")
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
