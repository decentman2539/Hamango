package catalog

import (
	"context"
	"database/sql"
	"errors"
)

// Each caller supplies one row per series under the name visible.
const seriesCoverID = `coalesce(
 (SELECT s.id FROM series_covers c JOIN series_members s ON s.id=c.book_id AND s.library_id=c.library_id AND s.series=c.series
 WHERE c.library_id=visible.library_id AND c.series=visible.series),
 (SELECT id FROM series_members WHERE library_id=visible.library_id AND series=visible.series ORDER BY ` + volumeOrder + ` LIMIT 1))`

func (s *Tags) SetSeriesCover(ref SeriesRef, book string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if book == "" {
		_, err = tx.Exec("DELETE FROM series_covers WHERE library_id=? AND series=?", ref.LibraryID, ref.Series)
	} else {
		var result sql.Result
		result, err = tx.Exec(`INSERT INTO series_covers(library_id,series,book_id)
 SELECT library_id,series,id FROM series_members WHERE library_id=? AND series=? AND id=?
 ON CONFLICT(library_id,series) DO UPDATE SET book_id=excluded.book_id`, ref.LibraryID, ref.Series, book)
		if err == nil {
			var n int64
			n, err = result.RowsAffected()
			if err == nil && n == 0 {
				return sql.ErrNoRows
			}
		}
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM series_artwork WHERE library_id=? AND series=?", ref.LibraryID, ref.Series); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Tags) SetSeriesArtwork(ctx context.Context, ref SeriesRef, thumbnail []byte) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := selectSeriesArtwork(ctx, tx, ref, thumbnail); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO series_artwork_candidates(library_id,series,thumbnail) VALUES(?,?,?)", ref.LibraryID, ref.Series, thumbnail); err != nil {
		return err
	}
	return tx.Commit()
}

func selectSeriesArtwork(ctx context.Context, tx *sql.Tx, ref SeriesRef, thumbnail []byte) error {
	result, err := tx.ExecContext(ctx, `INSERT INTO series_artwork(library_id,series,thumbnail)
 SELECT ?,?,? WHERE EXISTS(SELECT 1 FROM series_members WHERE library_id=? AND series=?)
 ON CONFLICT(library_id,series) DO UPDATE SET thumbnail=excluded.thumbnail`, ref.LibraryID, ref.Series, thumbnail, ref.LibraryID, ref.Series)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

func (s *Tags) SeriesArtwork(ctx context.Context, ref SeriesRef) ([]byte, error) {
	var thumbnail []byte
	err := s.reads.QueryRowContext(ctx, "SELECT thumbnail FROM series_artwork WHERE library_id=? AND series=?", ref.LibraryID, ref.Series).Scan(&thumbnail)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return thumbnail, err
}

func (s *Tags) SeriesCoverID(ctx context.Context, ref SeriesRef) (string, error) {
	var id sql.NullString
	err := s.reads.QueryRowContext(ctx, "SELECT "+seriesCoverID+" FROM (SELECT ? AS library_id, ? AS series) visible", ref.LibraryID, ref.Series).Scan(&id)
	if err == nil && !id.Valid {
		err = sql.ErrNoRows
	}
	return id.String, err
}
