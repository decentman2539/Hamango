package catalog

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

var ErrOfflineLibrary = errors.New("书库目录不可访问")

type OfflinePreview struct {
	Count    int    `json:"count"`
	Revision string `json:"revision,omitempty"`
}

func (lib *Library) PreviewOfflineVolumes(ctx context.Context, library string) (OfflinePreview, error) {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	ids, err := offlineVolumeIDs(ctx, lib.db, library)
	if err != nil {
		return OfflinePreview{}, err
	}
	scope, err := json.Marshal(ids)
	return OfflinePreview{Count: len(ids), Revision: offlineRevision(scope)}, err
}

func offlineRevision(scope []byte) string {
	hash := sha256.Sum256(scope)
	return hex.EncodeToString(hash[:])
}

var ErrOfflineCandidatesChanged = errors.New("离线卷册已变化，请重新检查")

func (lib *Library) ClearOfflineVolumes(ctx context.Context, library string, expected string, cleanup ...func(*sql.Tx, string) error) (int, error) {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	tx, err := lib.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	ids, err := offlineVolumeIDs(ctx, tx, library)
	if err != nil {
		return 0, err
	}
	scope, err := json.Marshal(ids)
	if err != nil {
		return 0, err
	}
	if offlineRevision(scope) != expected {
		return 0, ErrOfflineCandidatesChanged
	}
	if len(ids) == 0 {
		return 0, nil
	}
	for _, table := range []string{"archive_analysis", "book_ads", "metadata_edits", "source_metadata", "discovery", "book_tags", "series_covers", "book_marks"} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE book_id IN (SELECT value FROM json_each(?))", string(scope)); err != nil {
			return 0, err
		}
	}
	for _, remove := range cleanup {
		if err := remove(tx, string(scope)); err != nil {
			return 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM volume_identity WHERE id IN (SELECT value FROM json_each(?))", string(scope)); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	for _, id := range ids {
		delete(lib.imported, id)
	}
	return len(ids), nil
}

type offlineQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func offlineVolumeIDs(ctx context.Context, db offlineQuery, library string) ([]string, error) {
	var root string
	if err := db.QueryRowContext(ctx, "SELECT path FROM library_roots WHERE id=?", library).Scan(&root); err != nil {
		return nil, err
	}
	directory, err := os.Open(root)
	if err != nil {
		return nil, ErrOfflineLibrary
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil || !info.IsDir() {
		return nil, ErrOfflineLibrary
	}
	rows, err := db.QueryContext(ctx, `SELECT id,source FROM volume_identity v WHERE library_id=?
 AND NOT EXISTS(SELECT 1 FROM shelf WHERE id=v.id) AND NOT EXISTS(SELECT 1 FROM removed_books WHERE book_id=v.id) ORDER BY v.id`, library)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id, source string
		if err := rows.Scan(&id, &source); err != nil {
			return nil, err
		}
		relative := filepath.FromSlash(source)
		if !filepath.IsLocal(relative) {
			return nil, ErrOfflineLibrary
		}
		_, err := os.Lstat(filepath.Join(root, relative))
		if errors.Is(err, fs.ErrNotExist) {
			ids = append(ids, id)
		} else if err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if current, err := os.Stat(root); err != nil || !os.SameFile(info, current) {
		return nil, ErrOfflineLibrary
	}
	return ids, nil
}
