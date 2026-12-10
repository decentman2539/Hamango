package catalog

import "context"

type SeriesArtworkCandidate struct {
	ID       int64 `json:"id"`
	Selected bool  `json:"selected"`
}

func (s *Tags) SeriesArtworkCandidates(ctx context.Context, ref SeriesRef) ([]SeriesArtworkCandidate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id,coalesce(c.thumbnail=a.thumbnail,0) FROM series_artwork_candidates c
 LEFT JOIN series_artwork a USING(library_id,series) WHERE c.library_id=? AND c.series=? ORDER BY c.id DESC`, ref.LibraryID, ref.Series)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []SeriesArtworkCandidate{}
	for rows.Next() {
		var item SeriesArtworkCandidate
		if err := rows.Scan(&item.ID, &item.Selected); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Tags) SeriesArtworkImage(ctx context.Context, ref SeriesRef, id int64) ([]byte, error) {
	var image []byte
	err := s.db.QueryRowContext(ctx, "SELECT thumbnail FROM series_artwork_candidates WHERE library_id=? AND series=? AND id=?", ref.LibraryID, ref.Series, id).Scan(&image)
	return image, err
}

func (s *Tags) ChangeSeriesArtwork(ctx context.Context, ref SeriesRef, id int64, remove bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	query := "SELECT thumbnail FROM series_artwork_candidates WHERE library_id=? AND series=? AND id=?"
	if remove {
		query = "DELETE FROM series_artwork_candidates WHERE library_id=? AND series=? AND id=? RETURNING thumbnail"
	}
	var image []byte
	if err := tx.QueryRowContext(ctx, query, ref.LibraryID, ref.Series, id).Scan(&image); err != nil {
		return err
	}
	if remove {
		_, err = tx.ExecContext(ctx, "DELETE FROM series_artwork WHERE library_id=? AND series=? AND thumbnail=?", ref.LibraryID, ref.Series, image)
	} else {
		err = selectSeriesArtwork(ctx, tx, ref, image)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}
