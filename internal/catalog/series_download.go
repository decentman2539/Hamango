package catalog

import "context"

func (s *Tags) SeriesVolumeIDs(ctx context.Context, ref SeriesRef) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id FROM series_members WHERE library_id=? AND series=? ORDER BY "+volumeOrder, ref.LibraryID, ref.Series)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
