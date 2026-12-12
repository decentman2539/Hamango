package catalog

import "errors"

type ReadingCard struct {
	Book   ShelfItem `json:"book"`
	Page   int       `json:"page"`
	ReadAt int64     `json:"readAt"`
}

const cardColumns = "id,library_id,title,series,pages,modified"

func (s *Tags) ReadingCards(user int64, libraries []int64, incomplete bool, limit, offset int) ([]ReadingCard, error) {
	if limit < 1 || limit > 100 || offset < 0 {
		return nil, errors.New("invalid pagination")
	}
	scope, args := libraryFilter(libraries)
	query := "SELECT " + cardColumns + ",min(page,pages),read_at FROM progress JOIN shelf ON shelf.id=progress.book_id WHERE " + scope + " AND user_id=?"
	if incomplete {
		query += " AND page<pages"
	}
	rows, err := s.db.Query(query+" ORDER BY read_at DESC,book_id LIMIT ? OFFSET ?", append(args, user, limit, offset)...)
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

func (s *Tags) RecentCards(user int64, libraries []int64, bySeries bool) ([]ShelfItem, error) {
	scope, args := libraryFilter(libraries)
	source := " FROM shelf JOIN discovery ON book_id=id WHERE " + scope
	var query string
	if bySeries {
		query = `WITH visible AS (SELECT library_id,series,max(added) AS added` + source + `
 AND shelf.id NOT IN loose_books
 GROUP BY library_id,series ORDER BY added DESC,library_id,series LIMIT 12)
 SELECT cover.id,cover.library_id,cover.title,cover.series,cover.pages,cover.modified,0
 FROM visible JOIN shelf cover ON cover.id=` + seriesCoverID + ` ORDER BY visible.added DESC,visible.library_id,visible.series`
	} else {
		query = "SELECT " + cardColumns + "," + completedVolume + source + " ORDER BY added DESC,title,id LIMIT 12"
		args = append([]any{user}, args...)
	}
	rows, err := s.db.Query(query, args...)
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
