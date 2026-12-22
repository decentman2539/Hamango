package catalog

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path"
)

type RemovedBook struct {
	ID        string `json:"id"`
	LibraryID string `json:"libraryId"`
	Source    string `json:"source"`
}

const removedQuery = `SELECT v.id,v.library_id,v.source FROM removed_books r
 CROSS JOIN volume_identity v ON v.id=r.book_id`

func (lib *Library) RemovedBooks(ctx context.Context, library string) ([]RemovedBook, error) {
	query := removedQuery
	var args []any
	if library != "" {
		query += " WHERE v.library_id=? ORDER BY v.source"
		args = append(args, library)
	}
	rows, err := lib.sourceReader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []RemovedBook{}
	for rows.Next() {
		var item RemovedBook
		if err := rows.Scan(&item.ID, &item.LibraryID, &item.Source); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// Keep the identity and its reader data, but remove the online indices used
// for search, navigation and startup. Do not require write access to the root.
func (lib *Library) RemoveBook(ctx context.Context, id string) error {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	i, ok := lib.byID[id]
	if !ok {
		return sql.ErrNoRows
	}
	tx, err := lib.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO removed_books(book_id) VALUES(?)", id); err != nil {
		return err
	}
	if err = removeOnlineBook(tx, id); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	books := make([]Book, 0, len(lib.books)-1)
	books = append(books, lib.books[:i]...)
	books = append(books, lib.books[i+1:]...)
	byID := make(map[string]int, len(books))
	for j := range books {
		byID[books[j].ID] = j
	}
	lib.publishBooks(books, byID, false)
	return nil
}

func removeOnlineBook(tx *sql.Tx, id string) error {
	if _, err := tx.Exec("DELETE FROM shelf WHERE id=?", id); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM archive_analysis WHERE book_id=?", id)
	return err
}

var ErrRestoreBook = errors.New("无法恢复漫画，请检查原文件是否存在且可读取")

// Restoring a path uses the same archive checks as import. The exclusion is
// lifted only in the transaction that publishes the validated book.
func (lib *Library) RestoreBook(ctx context.Context, id string) (Book, error) {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	var item RemovedBook
	if err := lib.db.QueryRowContext(ctx, removedQuery+" WHERE r.book_id=?", id).Scan(&item.ID, &item.LibraryID, &item.Source); err != nil {
		return Book{}, err
	}
	sources, err := lib.Sources()
	if err != nil {
		return Book{}, err
	}
	for _, source := range sources {
		if source.ID != item.LibraryID {
			continue
		}
		target := &scanTarget{restoreID: id, validate: func(books []Book) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			for i := range books {
				if books[i].ID == id && books[i].LibraryID == item.LibraryID && books[i].Source == item.Source {
					return nil
				}
			}
			return ErrRestoreBook
		}}
		if _, err = lib.refresh([]Source{source}, true, false, nil, true, target, nil, path.Dir(item.Source)); err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
				return Book{}, ErrRestoreBook
			}
			return Book{}, err
		}
		book, _ := lib.lookup(id)
		return book, nil
	}
	return Book{}, sql.ErrNoRows
}
