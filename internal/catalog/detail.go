package catalog

import "database/sql"

type BookDetail struct {
	AdPages          []int             `json:"adPages,omitempty"`
	TagAliases       map[string]string `json:"tagAliases,omitempty"`
	ReadingDirection string            `json:"readingDirection"`
	Format           string            `json:"format"`
	FileVersion      string            `json:"fileVersion"`
	Book             Book              `json:"book"`
	Previous         string            `json:"previous"`
	Next             string            `json:"next"`
	Position         int               `json:"position"`
}

func (s *Tags) Detail(book Book) (BookDetail, error) {
	detail := BookDetail{Book: book, AdPages: book.AdPages(), Format: shelfFormat(book.Source), FileVersion: book.FileVersion()}
	tx, err := s.reads.Begin()
	if err != nil {
		return detail, err
	}
	defer tx.Rollback()
	var loose bool
	var revision int64
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM loose_books WHERE id=?),coalesce(max(revision),0) FROM tag_filter_changes", book.ID).Scan(&loose, &revision); err != nil {
		return detail, err
	}
	if loose {
		detail.Position = 1
	} else if idx := s.filter.Load(); idx != nil && idx.revision == revision && book.Series != "" {
		if err := detail.indexedPosition(idx); err != nil {
			return detail, err
		}
	} else if err := detail.readSeriesPosition(tx); err != nil {
		return detail, err
	}
	if err := tx.QueryRow("SELECT coalesce((SELECT reading_direction FROM series_metadata WHERE library_id=? AND series=? AND EXISTS (SELECT 1 FROM series_members WHERE id=?)), '')", book.LibraryID, book.Series, book.ID).Scan(&detail.ReadingDirection); err != nil {
		return detail, err
	}
	rows, err := tx.Query("SELECT tags.tag, "+tagAliases+" FROM book_tags tags WHERE book_id=? ORDER BY tags.tag", book.ID)
	if err != nil {
		return detail, err
	}
	defer rows.Close()
	detail.Book.Tags = []string{}
	detail.TagAliases = make(map[string]string)
	for rows.Next() {
		var tag, aliases string
		if err := rows.Scan(&tag, &aliases); err != nil {
			return detail, err
		}
		if aliases != "" {
			detail.TagAliases[tag] = aliases
		}
		detail.Book.Tags = append(detail.Book.Tags, tag)
	}
	return detail, rows.Err()
}

// Reuse the same immutable volume order as tag filtering. A real series
// excludes loose books with the same name. Never build the index on this path.
func (detail *BookDetail) indexedPosition(idx *tagIndex) error {
	book := detail.Book
	for _, r := range idx.scope([]string{book.LibraryID}, book.Series) {
		found := false
		for _, b := range idx.books[r.start:r.end] {
			if b.loose {
				continue
			}
			if found {
				detail.Next = b.id
				return nil
			}
			detail.Position++
			found = b.id == book.ID
			if !found {
				detail.Previous = b.id
			}
		}
		if found {
			return nil
		}
	}
	return sql.ErrNoRows
}

func (detail *BookDetail) readSeriesPosition(tx *sql.Tx) error {
	book := detail.Book
	rows, err := tx.Query("SELECT id FROM series_members WHERE library_id=? AND series=? ORDER BY "+volumeOrder, book.LibraryID, book.Series)
	if err != nil {
		return err
	}
	defer rows.Close()
	var id string
	for rows.Next() {
		if err := rows.Scan(&id); err != nil {
			return err
		}
		detail.Position++
		if id == book.ID {
			if rows.Next() {
				return rows.Scan(&detail.Next)
			}
			return rows.Err()
		}
		detail.Previous = id
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return sql.ErrNoRows
}
