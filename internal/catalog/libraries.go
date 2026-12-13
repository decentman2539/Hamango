package catalog

import (
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mattn/go-sqlite3"
)

// Keep public links independent of the local primary key and import order.
const libraryDigits = "0123456789"
const libraryLetters = "ABCDEFGHJKMNPQRSTVWXYZ"

var libraryAlphabet = base32.NewEncoding(libraryDigits + libraryLetters).WithPadding(base32.NoPadding)

func newLibraryPublicID() (string, error) {
	var raw [8]byte
	for {
		if _, err := rand.Read(raw[:]); err != nil {
			return "", err
		}
		id := libraryAlphabet.EncodeToString(raw[:])
		if strings.ContainsAny(id, libraryDigits) && strings.ContainsAny(id, libraryLetters) {
			return id, nil
		}
	}
}

func initializeLibraryIDs(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('library_roots') WHERE name='public_id')").Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if _, err := tx.Exec("ALTER TABLE library_roots ADD COLUMN public_id TEXT"); err != nil {
			return err
		}
	}
	for {
		var id int64
		err := tx.QueryRow("SELECT id FROM library_roots WHERE public_id IS NULL LIMIT 1").Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		publicID, err := newLibraryPublicID()
		if err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE library_roots SET public_id=? WHERE id=?", publicID, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("CREATE UNIQUE INDEX IF NOT EXISTS library_public_id ON library_roots(public_id)"); err != nil {
		return err
	}
	return tx.Commit()
}

// ResolveLibraryID also accepts internal IDs from existing API clients.
func (lib *Library) ResolveLibraryID(key string) (int64, error) {
	if id, err := strconv.ParseInt(key, 10, 64); err == nil {
		return id, nil
	}
	var id int64
	err := lib.db.QueryRow("SELECT id FROM library_roots WHERE public_id=?", key).Scan(&id)
	return id, err
}

func (lib *Library) LibraryPublicID(id int64) (string, error) {
	var key string
	err := lib.db.QueryRow("SELECT public_id FROM library_roots WHERE id=?", id).Scan(&key)
	return key, err
}

type Source struct {
	PublicID  string `json:"publicId"`
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Path      string `json:"-"`
	ScanHours int    `json:"scanHours"`
}

func (lib *Library) Sources() ([]Source, error) {
	sources := []Source{}
	rows, err := lib.db.Query("SELECT id,name,path,scan_hours,public_id FROM library_roots ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s Source
		if err := rows.Scan(&s.ID, &s.Name, &s.Path, &s.ScanHours, &s.PublicID); err != nil {
			return nil, err
		}
		sources = append(sources, s)
	}
	return sources, rows.Err()
}

func (lib *Library) AddLibrary(name, path string) (Source, error) {
	var source Source
	name = strings.TrimSpace(name)
	if name == "" || !filepath.IsAbs(path) {
		return source, errors.New("请填写书库名称及绝对目录")
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return source, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return source, err
	}
	if !info.IsDir() {
		return source, errors.New("请选择目录")
	}
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	sources, err := lib.Sources()
	if err != nil {
		return source, err
	}
	for _, existing := range sources {
		root, err := filepath.Abs(existing.Path)
		if err != nil {
			return source, err
		}
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			root = resolved
		}
		existingInfo, _ := os.Stat(root)
		if existing.Name == name || containsLibraryPath(root, path) || containsLibraryPath(path, root) ||
			hasDirectoryAncestor(path, existingInfo) || hasDirectoryAncestor(root, info) {
			return source, errors.New("书库名称重复或目录重叠")
		}
	}
	var lastID int64
	if err := lib.db.QueryRow("SELECT last_id FROM library_id_sequence WHERE singleton=1").Scan(&lastID); err != nil {
		return source, err
	}
	source = Source{ID: lastID + 1, Name: name, Path: path}
	_, err = lib.refresh([]Source{source}, false, false, &source, false, nil, nil)
	if err != nil {
		return Source{}, err
	}
	return source, nil
}

// Bind mounts can expose a library root under an unrelated absolute path.
func hasDirectoryAncestor(path string, directory os.FileInfo) bool {
	if directory == nil {
		return false
	}
	for {
		info, err := os.Stat(path)
		if err == nil && os.SameFile(info, directory) {
			return true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}

func containsLibraryPath(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(relative)
}

var ErrLibraryName = errors.New("书库名称不能为空")
var ErrDuplicateLibraryName = errors.New("书库名称已存在")

func (lib *Library) RenameLibrary(id int64, name string) (Source, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Source{}, ErrLibraryName
	}
	var source Source
	err := lib.db.QueryRow("UPDATE library_roots SET name=? WHERE id=? RETURNING id,name,path,scan_hours,public_id", name, id).Scan(&source.ID, &source.Name, &source.Path, &source.ScanHours, &source.PublicID)
	var constraint sqlite3.Error
	if errors.As(err, &constraint) && constraint.ExtendedCode == sqlite3.ErrConstraintUnique {
		return Source{}, ErrDuplicateLibraryName
	}
	return source, err
}

var ErrScanHours = errors.New("无效的扫描频率")

func (lib *Library) SetLibraryScanHours(id int64, hours int) error {
	switch hours {
	case 0, 1, 24, 168:
	default:
		return ErrScanHours
	}
	result, err := lib.db.Exec("UPDATE library_roots SET scan_hours=? WHERE id=?", hours, id)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err == nil && changed == 0 {
		return sql.ErrNoRows
	}
	return err
}
