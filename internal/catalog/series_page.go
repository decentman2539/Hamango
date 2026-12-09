package catalog

import (
	"context"
	"encoding/hex"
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

func (s *Tags) SeriesPage(ctx context.Context, libraries []int64, search string, limit, offset int) (SeriesPage, error) {
	return s.seriesPage(ctx, ShelfFilter{Libraries: libraries, Limit: limit, Offset: offset}, search)
}

func (s *Tags) FilteredSeriesPage(ctx context.Context, filter ShelfFilter) (SeriesPage, error) {
	return s.seriesPage(ctx, filter, "")
}

func (s *Tags) seriesPage(ctx context.Context, filter ShelfFilter, seriesName string) (SeriesPage, error) {
	limit, offset := filter.Limit, filter.Offset
	page := SeriesPage{Items: []SeriesCard{}}
	if limit < 1 || limit > 100 || offset < 0 {
		return page, errors.New("invalid pagination")
	}
	order := "visible.library_id,visible.series"
	groupColumns := "library_id,series,count(*) AS volumes"
	var sortArgs []any
	switch filter.Sort {
	case "":
	case "random":
		order = "random()"
	case "collection":
		if filter.CollectionID <= 0 {
			return page, ErrShelfSort
		}
		groupColumns += `, (SELECT member.key FROM collections c JOIN json_each(c.books) member
    WHERE c.id=? AND json_extract(member.value,'$.libraryId')=shelf.library_id
      AND json_extract(member.value,'$.series')=shelf.series) AS collection_position`
		sortArgs = []any{filter.CollectionID}
		order = "visible.collection_position,visible.series,visible.library_id"
	case "name-asc":
		order = "visible.series ASC,visible.library_id"
	case "name-desc":
		order = "visible.series DESC,visible.library_id"
	case "volumes-desc":
		order = "visible.volumes DESC,visible.series,visible.library_id"
	case "volumes-asc":
		order = "visible.volumes ASC,visible.series,visible.library_id"
	case "read-desc", "read-asc":
		groupColumns += ",max(nullif(p.read_at,0)) AS read_at"
		direction := "DESC"
		if filter.Sort == "read-asc" {
			direction = "ASC"
		}
		order = "visible.read_at " + direction + " NULLS LAST,visible.series,visible.library_id"
	case "release-desc", "release-asc":
		groupColumns += ",min(nullif(shelf.release_date,'')) AS released"
		direction := "DESC"
		if filter.Sort == "release-asc" {
			direction = "ASC"
		}
		order = "visible.released " + direction + " NULLS LAST,visible.series,visible.library_id"
	case "added-desc", "added-asc":
		groupColumns += ",min((SELECT added FROM discovery WHERE book_id=shelf.id)) AS added"
		direction := "DESC"
		if filter.Sort == "added-asc" {
			direction = "ASC"
		}
		order = "visible.added " + direction + " NULLS LAST,visible.series,visible.library_id"
	case "updated-desc", "updated-asc":
		groupColumns += ",max(julianday(shelf.modified)) AS updated"
		direction := "DESC"
		if filter.Sort == "updated-asc" {
			direction = "ASC"
		}
		order = "visible.updated " + direction + " NULLS LAST,visible.series,visible.library_id"
	default:
		seed, ok := strings.CutPrefix(filter.Sort, "random-")
		if !ok || len(seed) != 8 {
			return page, ErrShelfSort
		}
		if _, err := hex.DecodeString(seed); err != nil {
			return page, ErrShelfSort
		}
		groupColumns += ",series_shuffle(?,library_id,series) AS shuffled"
		sortArgs = []any{strings.ToLower(seed)}
		order = "visible.shuffled,visible.series,visible.library_id"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	selection, args, err := shelfSelection(ctx, tx, filter)
	if err != nil {
		return page, err
	}
	args = append(sortArgs, args...)
	groups := "SELECT " + groupColumns + selection + " GROUP BY library_id,series"
	if seriesName != "" {
		groups = "SELECT * FROM (" + groups + ") WHERE instr(unicode_lower(series),?)>0 OR (library_id,series) IN (" + seriesAliasMatches + ")"
		term := strings.ToLower(seriesName)
		args = append(args, term, term)
	}
	query := `WITH grouped AS MATERIALIZED (` + groups + `),
 visible AS (SELECT * FROM grouped visible ORDER BY ` + order + ` LIMIT ? OFFSET ?),
 totals AS (SELECT count(*) AS total FROM grouped)
 SELECT totals.total, cover.id IS NOT NULL, coalesce(visible.library_id,0),
 coalesce(visible.series,''), coalesce(visible.volumes,0), coalesce(cover.id,''), coalesce(cover.modified,'')
 FROM totals LEFT JOIN visible ON true LEFT JOIN shelf cover ON cover.id=` + seriesCoverID + `
 ORDER BY ` + order
	rows, err := tx.QueryContext(ctx, query, append(args, limit, offset)...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var series SeriesCard
		var hasCard bool
		if err := rows.Scan(&page.Total, &hasCard, &series.LibraryID, &series.Series, &series.Volumes, &series.CoverID, &series.Modified); err != nil {
			return page, err
		}
		if hasCard {
			page.Items = append(page.Items, series)
		}
	}
	return page, rows.Err()
}
