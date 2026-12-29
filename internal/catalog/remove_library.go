package catalog

import (
	"database/sql"
	"errors"
)

var ErrPrimaryLibrary = errors.New("主书库由启动配置管理")

// RemoveLibrary removes catalog records and invokes the owning stores' cleanup
// in the same transaction. Volume identities remain available until cleanup ends.
func (lib *Library) RemoveLibrary(id string, cleanup ...func(*sql.Tx, string) error) error {
	if id == lib.primaryID {
		return ErrPrimaryLibrary
	}
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	lib.sourceMu.Lock()
	defer lib.sourceMu.Unlock()
	tx, err := lib.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var root string
	if err := tx.QueryRow("DELETE FROM library_roots WHERE id=? RETURNING path", id).Scan(&root); err != nil {
		return err
	}
	for _, statement := range []string{
		"DELETE FROM shelf WHERE library_id=?",
		"DELETE FROM removed_books WHERE book_id IN (SELECT id FROM volume_identity WHERE library_id=?)",
		"DELETE FROM series_favorites WHERE library_id=?",
		"DELETE FROM archive_analysis WHERE book_id IN (SELECT id FROM volume_identity WHERE library_id=?)",
		"DELETE FROM book_ads WHERE book_id IN (SELECT id FROM volume_identity WHERE library_id=?)",
		"DELETE FROM metadata_edits WHERE book_id IN (SELECT id FROM volume_identity WHERE library_id=?)",
		"DELETE FROM source_metadata WHERE book_id IN (SELECT id FROM volume_identity WHERE library_id=?)",
		"DELETE FROM discovery WHERE book_id IN (SELECT id FROM volume_identity WHERE library_id=?)",
		"DELETE FROM book_marks WHERE book_id IN (SELECT id FROM volume_identity WHERE library_id=?)",
	} {
		if _, err := tx.Exec(statement, id); err != nil {
			return err
		}
	}
	for _, remove := range cleanup {
		if err := remove(tx, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("DELETE FROM volume_identity WHERE library_id=?", id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	books := make([]Book, 0, len(lib.books))
	byID := make(map[string]int)
	for _, book := range lib.books {
		if book.LibraryID == id {
			delete(lib.imported, book.ID)
			continue
		}
		byID[book.ID] = len(books)
		books = append(books, book)
	}
	for path := range lib.invalidZIP {
		if containsLibraryPath(root, path) {
			delete(lib.invalidZIP, path)
		}
	}
	lib.publishBooks(books, byID, true)
	lib.mu.Lock()
	delete(lib.excludedFromWorks, id)
	lib.imageSearch.setLibrary(Source{ID: id})
	lib.mu.Unlock()
	return nil
}
