package catalog

import "errors"

type ReadingCard struct {
	Book   ShelfItem `json:"book"`
	Page   int       `json:"page"`
	ReadAt int64     `json:"readAt"`
}

const cardColumns = "id,library_id,title,series,pages,modified"

func (s *Tags) ReadingCards(user int64, libraries []string, incomplete bool, limit, offset int) ([]ReadingCard, error) {
	// Allow a lookahead row for hasNext on a full history page.
	if limit < 1 || limit > MaxShelfPageSize+1 || offset < 0 {
		return nil, errors.New("invalid pagination")
	}
	scope, args := libraryFilter(libraries)
	// History displays body positions but the stored bookmark is always a file page.
	query := `SELECT id,library_id,title,series,pages-coalesce(json_array_length(a.hidden),0),modified,
 CASE WHEN a.hidden IS NULL THEN min(page,pages)
 ELSE max(1,min(page,pages)-(SELECT count(*) FROM json_each(a.hidden) WHERE value<=page)) END,read_at
 FROM progress JOIN shelf ON shelf.id=progress.book_id LEFT JOIN book_ads a ON a.book_id=shelf.id
 WHERE ` + scope + " AND user_id=?"
	if incomplete {
		query += " AND page<coalesce(a.last_page,pages)"
	}
	rows, err := s.reads.Query(query+" ORDER BY read_at DESC,progress.book_id LIMIT ? OFFSET ?", append(args, user, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cards := []ReadingCard{}
	for rows.Next() {
		var card ReadingCard
		b := &card.Book
		if err := rows.Scan(&b.ID, &b.LibraryID, &b.Title, &b.Series, &b.Pages, &b.Modified, &card.Page, &card.ReadAt); err != nil {
			return nil, err
		}
		cards = append(cards, card)
	}
	return cards, rows.Err()
}

func (s *Tags) RecentCards(user int64, libraries []string, bySeries bool) ([]ShelfItem, error) {
	// Only consider whole timestamp batches, so title/series tie-breaks
	// remain exact. Sparse permissions, large imports and repeated series
	// may leave fewer than 12 cards; then run the unrestricted query.
	cards, err := s.recentCards(user, libraries, bySeries, true)
	if err != nil || len(cards) == 12 {
		return cards, err
	}
	return s.recentCards(user, libraries, bySeries, false)
}

func (s *Tags) recentCards(user int64, libraries []string, bySeries, recentOnly bool) ([]ShelfItem, error) {
	scope, args := libraryFilter(libraries)
	source := " FROM shelf JOIN discovery ON book_id=id WHERE " + scope
	if recentOnly {
		// Keep discovery as the outer loop for a bounded index range scan.
		source = ` FROM discovery CROSS JOIN shelf ON book_id=id
 WHERE added > (SELECT added FROM discovery ORDER BY added DESC LIMIT 1 OFFSET 128) AND ` + scope
	}
	var query string
	if bySeries {
		query = `WITH visible AS (SELECT library_id,series,max(added) AS added` + source + `
 AND shelf.loose=0
 GROUP BY library_id,series ORDER BY added DESC,library_id,series LIMIT 12)
 SELECT cover.id,cover.library_id,cover.title,cover.series,cover.pages,cover.modified,0
 FROM visible JOIN shelf cover ON cover.id=` + seriesCoverID + ` ORDER BY visible.added DESC,visible.library_id,visible.series`
	} else {
		query = "SELECT " + cardColumns + "," + completedVolume + source + " ORDER BY added DESC,title,id LIMIT 12"
		args = append([]any{user}, args...)
	}
	rows, err := s.reads.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cards := []ShelfItem{}
	for rows.Next() {
		var b ShelfItem
		if err := rows.Scan(&b.ID, &b.LibraryID, &b.Title, &b.Series, &b.Pages, &b.Modified, &b.Completed); err != nil {
			return nil, err
		}
		cards = append(cards, b)
	}
	return cards, rows.Err()
}
