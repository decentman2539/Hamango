package catalog

import "errors"

type SeriesCard struct {
	SeriesRef
	Volumes  int    `json:"volumes"`
	CoverID  string `json:"coverId"`
	Modified string `json:"modified"`
}

type SeriesPage struct {
	Items []SeriesCard `json:"items"`
	Total int          `json:"total"`
}

func (s *Tags) SeriesPage(libraries []int64, search string, limit, offset int) (SeriesPage, error) {
	page := SeriesPage{Items: []SeriesCard{}}
	if limit < 1 || limit > 100 || offset < 0 {
		return page, errors.New("invalid pagination")
	}
	scope, args := libraryFilter(libraries)
	groups := "SELECT library_id,series,count(*) AS volumes FROM shelf WHERE " + scope
	if search != "" {
		groups += " AND instr(lower(series),lower(?))>0"
		args = append(args, search)
	}
	groups += " GROUP BY library_id,series"
	tx, err := s.db.Begin()
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	if err := tx.QueryRow("SELECT count(*) FROM ("+groups+")", args...).Scan(&page.Total); err != nil {
		return page, err
	}
	query := `WITH visible AS (` + groups + ` ORDER BY library_id,series LIMIT ? OFFSET ?)
 SELECT visible.library_id,visible.series,visible.volumes,cover.id,cover.modified
 FROM visible JOIN shelf cover ON cover.id=(
 SELECT id FROM shelf WHERE library_id=visible.library_id AND series=visible.series ORDER BY title,id LIMIT 1)
 ORDER BY visible.library_id,visible.series`
	rows, err := tx.Query(query, append(args, limit, offset)...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var series SeriesCard
		if err := rows.Scan(&series.LibraryID, &series.Series, &series.Volumes, &series.CoverID, &series.Modified); err != nil {
			return page, err
		}
		page.Items = append(page.Items, series)
	}
	return page, rows.Err()
}
