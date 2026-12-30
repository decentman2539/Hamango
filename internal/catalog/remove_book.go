package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"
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

type RemovalSelection struct {
	Books  []string    `json:"books"`
	Series []SeriesRef `json:"series"`
}

var ErrRemovalChanged = errors.New("选中的漫画已变化，请重新确认")

// Resolve against one published snapshot (mu.RLock or scanMu). Match
// series_members: a directory takes precedence over same-named loose files.
func (lib *Library) removalScope(selection RemovalSelection) (map[string]bool, []byte, error) {
	ids := make(map[string]bool, len(selection.Books))
	for _, id := range selection.Books {
		if _, ok := lib.byID[id]; !ok {
			return nil, nil, sql.ErrNoRows
		}
		ids[id] = true
	}
	if len(selection.Series) > 0 {
		groups := make(map[SeriesRef]bool, len(selection.Series))
		for _, ref := range selection.Series {
			if _, known := lib.series[ref]; !known {
				return nil, nil, sql.ErrNoRows
			}
			groups[ref] = true
		}
		for i := range lib.books {
			book := &lib.books[i]
			ref := SeriesRef{book.LibraryID, book.Series}
			if groups[ref] && (!book.isLoose() || lib.series[ref].directories == 0) {
				ids[book.ID] = true
			}
		}
	}
	if len(ids) == 0 {
		return nil, nil, sql.ErrNoRows
	}
	ordered := make([]string, 0, len(ids))
	for id := range ids {
		ordered = append(ordered, id)
	}
	slices.Sort(ordered)
	scope, err := json.Marshal(ordered)
	return ids, scope, err
}

func (lib *Library) PreviewRemoval(selection RemovalSelection) (VolumePreview, error) {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	ids, scope, err := lib.removalScope(selection)
	if err != nil {
		return VolumePreview{}, err
	}
	return VolumePreview{Count: len(ids), Revision: volumeRevision(scope)}, nil
}

func (lib *Library) RemoveBook(ctx context.Context, id string) error {
	_, err := lib.removeBooks(ctx, RemovalSelection{Books: []string{id}}, "")
	return err
}

func (lib *Library) RemoveBooks(ctx context.Context, selection RemovalSelection, revision string) (int, error) {
	if revision == "" {
		return 0, ErrRemovalChanged
	}
	return lib.removeBooks(ctx, selection, revision)
}

// Keep identities and reader data. Publish only once, after committing all IDs.
func (lib *Library) removeBooks(ctx context.Context, selection RemovalSelection, revision string) (int, error) {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	ids, scope, err := lib.removalScope(selection)
	if err != nil {
		return 0, err
	}
	if revision != "" && volumeRevision(scope) != revision {
		return 0, ErrRemovalChanged
	}
	tx, err := lib.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	for _, statement := range []string{
		"INSERT INTO removed_books(book_id) SELECT value FROM json_each(?)",
		"DELETE FROM shelf WHERE id IN (SELECT value FROM json_each(?))",
		"DELETE FROM archive_analysis WHERE book_id IN (SELECT value FROM json_each(?))",
	} {
		if _, err = tx.ExecContext(ctx, statement, string(scope)); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	books := make([]Book, 0, len(lib.books)-len(ids))
	byID := make(map[string]int, cap(books))
	for i := range lib.books {
		book := &lib.books[i]
		if ids[book.ID] {
			continue
		}
		byID[book.ID] = len(books)
		books = append(books, *book)
	}
	lib.publishBooks(books, byID, false)
	return len(ids), nil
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
		if _, err = lib.refresh(context.Background(), []Source{source}, true, false, true, target, nil, path.Dir(item.Source)); err != nil {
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
