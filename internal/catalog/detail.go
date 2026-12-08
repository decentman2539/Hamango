package catalog

type BookDetail struct {
	Book     Book   `json:"book"`
	Previous string `json:"previous"`
	Next     string `json:"next"`
	Position int    `json:"position"`
}

func (s *Tags) Detail(book Book) (BookDetail, error) {
	detail := BookDetail{Book: book}
	tx, err := s.db.Begin()
	if err != nil {
		return detail, err
	}
	defer tx.Rollback()
	err = tx.QueryRow(`SELECT previous, next, position FROM (
 SELECT id,lag(id,1,'') OVER series_order AS previous,
 lead(id,1,'') OVER series_order AS next,row_number() OVER series_order AS position
 FROM shelf WHERE library_id=? AND series=?
 WINDOW series_order AS (ORDER BY `+volumeOrder+`)
 ) WHERE id=?`, book.LibraryID, book.Series, book.ID).Scan(&detail.Previous, &detail.Next, &detail.Position)
	if err != nil {
		return detail, err
	}
	rows, err := tx.Query("SELECT tag FROM book_tags WHERE book_id=? ORDER BY tag", book.ID)
	if err != nil {
		return detail, err
	}
	defer rows.Close()
	detail.Book.Tags = []string{}
	for rows.Next() {
		var tag string
		if err := rows.Scan(&tag); err != nil {
			return detail, err
		}
		detail.Book.Tags = append(detail.Book.Tags, tag)
	}
	return detail, rows.Err()
}
