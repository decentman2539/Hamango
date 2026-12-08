package catalog

import "errors"

type SeriesPage struct {
	Items []SeriesRef `json:"items"`
	Total int         `json:"total"`
}

func (s *Tags) SeriesPage(libraries []int64, search string, limit, offset int) (SeriesPage, error) {
	page := SeriesPage{Items: []SeriesRef{}}
	if limit < 1 || limit > 100 || offset < 0 {
		return page, errors.New("invalid pagination")
	}
	scope, args := libraryFilter(libraries)
	groups := "SELECT DISTINCT library_id,series FROM shelf WHERE " + scope
	if search != "" {
		groups += " AND instr(lower(series),lower(?))>0"
		args = append(args, search)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	if err := tx.QueryRow("SELECT count(*) FROM ("+groups+")", args...).Scan(&page.Total); err != nil {
		return page, err
	}
	rows, err := tx.Query(groups+" ORDER BY library_id,series LIMIT ? OFFSET ?", append(args, limit, offset)...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var series SeriesRef
		if err := rows.Scan(&series.LibraryID, &series.Series); err != nil {
			return page, err
		}
		page.Items = append(page.Items, series)
	}
	return page, rows.Err()
}
