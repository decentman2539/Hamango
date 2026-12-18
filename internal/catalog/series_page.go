package catalog

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
)

const mixedName = "CASE WHEN shelf.loose=1 THEN shelf.title ELSE shelf.series END"

type SeriesCard struct {
	SeriesRef
	Volumes   int    `json:"volumes"`
	CoverID   string `json:"coverId"`
	Modified  string `json:"modified"`
	BookID    string `json:"bookId,omitempty"`
	Completed bool   `json:"completed,omitempty"`
	Title     string `json:"title,omitempty"`
	Pages     int    `json:"pages,omitempty"`
}

type MixedTotals struct {
	SeriesTotal int `json:"seriesTotal"`
	BookTotal   int `json:"bookTotal"`
}

type SeriesPage struct {
	*MixedTotals
	Items []SeriesCard `json:"items"`
	Total int          `json:"total"`
}

func (s *Tags) SeriesPage(ctx context.Context, libraries []string, search string, limit, offset int) (SeriesPage, error) {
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
		groupColumns += ",max(" + updatedTime + ") AS updated"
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
	if filter.Mixed {
		page.MixedTotals = &MixedTotals{}
	}
	if filter.Mixed && len(filter.Libraries) == 1 {
		// Probe shelf_by_kind in the page's snapshot. Without root files the
		// series index covers grouping and initials, but callers still need both totals.
		var hasSeries, hasLoose bool
		if err := tx.QueryRowContext(ctx, `SELECT
 EXISTS(SELECT 1 FROM shelf WHERE library_id=?1 AND loose=0),
 EXISTS(SELECT 1 FROM shelf WHERE library_id=?1 AND loose=1)`, filter.Libraries[0]).Scan(&hasSeries, &hasLoose); err != nil {
			return page, err
		}
		filter.Mixed = hasLoose
		// Root files are already individual cards. Reuse the title index and count.
		if !hasSeries && (filter.Sort == "" || filter.Sort == "name-asc" || filter.Sort == "name-desc") {
			order := "title,id"
			if filter.Sort == "name-desc" {
				order = "title DESC,id"
			}
			books, err := s.shelfPage(ctx, tx, filter, order)
			if err != nil {
				return page, err
			}
			page.Total = books.Total
			page.BookTotal = books.Total
			for _, b := range books.Items {
				page.Items = append(page.Items, SeriesCard{SeriesRef: SeriesRef{LibraryID: b.LibraryID, Series: b.Series}, BookID: b.ID, CoverID: b.ID, Volumes: 1, Title: b.Title, Pages: b.Pages, Modified: b.Modified, Completed: b.Completed})
			}
			return page, nil
		}
	}
	selection, err := s.shelfSelection(ctx, tx, filter, "")
	if err != nil {
		return page, err
	}
	args := append(sortArgs, selection.args...)
	groupBy := "library_id,series"
	if filter.Mixed {
		groupColumns += ",CASE WHEN shelf.loose=1 THEN shelf.id END AS loose_id," + mixedName + " AS display_name"
		groupBy += ",loose_id"
		order = strings.ReplaceAll(order, "visible.series", "visible.display_name") + ",visible.loose_id"
	} else {
		groupColumns += ",NULL AS loose_id"
	}
	groups := "SELECT " + groupColumns + selection.clause + " GROUP BY " + groupBy
	if seriesName != "" {
		groups = "SELECT * FROM (" + groups + ") WHERE instr(unicode_lower(series),?)>0 OR (library_id,series) IN (" + seriesAliasMatches + ")"
		term := strings.ToLower(seriesName)
		args = append(args, term, term)
	}
	args = append(args, limit, offset)
	completed := "0"
	if filter.Mixed && filter.IncludeProgress {
		completed = "EXISTS(SELECT 1 FROM progress r WHERE r.book_id=visible.loose_id AND r.user_id=? AND r.page>=" + lastPageSQL("cover") + ")"
		args = append(args, filter.UserID)
	}
	query := `WITH grouped AS MATERIALIZED (` + groups + `),
 visible AS (SELECT * FROM grouped visible ORDER BY ` + order + ` LIMIT ? OFFSET ?),
 totals AS (SELECT count(*) AS total,count(loose_id) AS books FROM grouped)
 SELECT totals.total, totals.books, cover.id IS NOT NULL, coalesce(visible.library_id,''),
 coalesce(visible.loose_id,''),iif(visible.loose_id IS NULL,'',cover.title),iif(visible.loose_id IS NULL,0,cover.pages),
 coalesce(visible.series,''), coalesce(visible.volumes,0), coalesce(cover.id,''), coalesce(cover.modified,''),` + completed + `
 FROM totals LEFT JOIN visible ON true LEFT JOIN shelf cover ON cover.id=coalesce(visible.loose_id,` + seriesCoverID + `)
 ORDER BY ` + order
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var series SeriesCard
		var hasCard bool
		var books int
		if err := rows.Scan(&page.Total, &books, &hasCard, &series.LibraryID, &series.BookID, &series.Title, &series.Pages, &series.Series, &series.Volumes, &series.CoverID, &series.Modified, &series.Completed); err != nil {
			return page, err
		}
		if page.MixedTotals != nil {
			page.SeriesTotal, page.BookTotal = page.Total-books, books
		}
		if hasCard {
			page.Items = append(page.Items, series)
		}
	}
	return page, rows.Err()
}
