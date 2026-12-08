package catalog

import (
	"errors"
	"strings"
)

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
	groups := "SELECT DISTINCT library_id,series FROM shelf WHERE " + scope
	if search != "" {
		groups = "SELECT library_id,series FROM (" + groups + ") WHERE instr(unicode_lower(series),?)>0"
		args = append(args, strings.ToLower(search))
	}
	tx, err := s.db.Begin()
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	if err := tx.QueryRow("SELECT count(*) FROM ("+groups+")", args...).Scan(&page.Total); err != nil {
		return page, err
	}
	if offset >= page.Total {
		return page, nil
	}
	query := `WITH visible AS (` + groups + ` ORDER BY library_id,series LIMIT ? OFFSET ?)
 SELECT visible.library_id,visible.series,
 (SELECT count(*) FROM shelf s WHERE s.library_id=visible.library_id AND s.series=visible.series),cover.id,cover.modified
 FROM visible JOIN shelf cover ON cover.id=` + seriesCoverID + `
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
