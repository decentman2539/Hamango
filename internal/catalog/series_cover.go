package catalog

import "database/sql"

// Each caller supplies one row per series under the name visible.
const seriesCoverID = `coalesce(
 (SELECT s.id FROM series_covers c JOIN shelf s ON s.id=c.book_id AND s.library_id=c.library_id AND s.series=c.series
 WHERE c.library_id=visible.library_id AND c.series=visible.series),
 (SELECT id FROM shelf WHERE library_id=visible.library_id AND series=visible.series ORDER BY ` + volumeOrder + ` LIMIT 1))`

func (s *Tags) SetSeriesCover(ref SeriesRef, book string) error {
	if book == "" {
		_, err := s.db.Exec("DELETE FROM series_covers WHERE library_id=? AND series=?", ref.LibraryID, ref.Series)
		return err
	}
	result, err := s.db.Exec(`INSERT INTO series_covers(library_id,series,book_id)
 SELECT library_id,series,id FROM shelf WHERE library_id=? AND series=? AND id=?
 ON CONFLICT(library_id,series) DO UPDATE SET book_id=excluded.book_id`, ref.LibraryID, ref.Series, book)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}
