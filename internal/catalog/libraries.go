package catalog

import (
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/base32"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mattn/go-sqlite3"
)

//go:embed library_roots.sql
var librarySchema string

const libraryDigits = "0123456789"
const libraryLetters = "ABCDEFGHJKMNPQRSTVWXYZ"

var libraryAlphabet = base32.NewEncoding(libraryDigits + libraryLetters).WithPadding(base32.NoPadding)

func newLibraryID(random io.Reader, sources []Source) (string, error) {
	var raw [5]byte
	for {
		if _, err := io.ReadFull(random, raw[:]); err != nil {
			return "", err
		}
		id := libraryAlphabet.EncodeToString(raw[:])
		if ValidLibraryID(id) && !slices.ContainsFunc(sources, func(s Source) bool { return s.ID == id }) {
			return id, nil
		}
	}
}

func ValidLibraryID(id string) bool {
	return len(id) == 8 && strings.ContainsAny(id, libraryDigits) && strings.ContainsAny(id, libraryLetters) && strings.Trim(id, libraryDigits+libraryLetters) == ""
}

func openPrimaryLibrary(db *sql.DB, root string) (string, error) {
	if _, err := db.Exec(librarySchema); err != nil {
		return "", fmt.Errorf("初始化书库失败，旧库需先运行 scripts/migrate_library_ids.py: %w", err)
	}
	var hasAutoCollections bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('library_roots') WHERE name='auto_collections')").Scan(&hasAutoCollections); err != nil {
		return "", err
	}
	if !hasAutoCollections {
		if _, err := db.Exec("ALTER TABLE library_roots ADD COLUMN auto_collections INTEGER NOT NULL DEFAULT 1 CHECK(auto_collections IN (0,1))"); err != nil {
			return "", err
		}
	}
	var id, path string
	var primary bool
	err := db.QueryRow("SELECT id,path,is_primary FROM library_roots ORDER BY is_primary DESC LIMIT 1").Scan(&id, &path, &primary)
	if errors.Is(err, sql.ErrNoRows) {
		id, err = newLibraryID(rand.Reader, nil)
		if err == nil {
			_, err = db.Exec("INSERT INTO library_roots(id,name,path,is_primary,auto_collections) VALUES(?,'我的书库',?,1,0)", id, root)
		}
	} else if err == nil && !primary {
		return "", errors.New("缺少主书库")
	} else if err == nil && !ValidLibraryID(id) {
		return "", errors.New("书库标识格式已变更，请先运行 scripts/migrate_library_ids.py")
	} else if err == nil && path != root {
		_, err = db.Exec("UPDATE library_roots SET path=? WHERE id=?", root, id)
	}
	return id, err
}

type Source struct {
	Primary         bool   `json:"primary"`
	ID              string `json:"id"`
	Name            string `json:"name"`
	Path            string `json:"-"`
	ScanHours       int    `json:"scanHours"`
	AutoCollections bool   `json:"autoCollections"`
}

func (lib *Library) Sources() ([]Source, error) {
	sources := []Source{}
	rows, err := lib.sourceReader.Query("SELECT id,name,path,scan_hours,is_primary,auto_collections FROM library_roots ORDER BY is_primary DESC,name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s Source
		if err := rows.Scan(&s.ID, &s.Name, &s.Path, &s.ScanHours, &s.Primary, &s.AutoCollections); err != nil {
			return nil, err
		}
		sources = append(sources, s)
	}
	return sources, rows.Err()
}

type LibraryStats struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Books  int    `json:"books"`
	Series int    `json:"series"`
	Bytes  int64  `json:"bytes"`
	Pages  int    `json:"pages"`
}

// LibraryStats joins current names (including empty libraries) with the
// immutable totals from the last published scan, without touching the files.
func (lib *Library) LibraryStats() ([]LibraryStats, error) {
	sources, err := lib.Sources()
	if err != nil {
		return nil, err
	}
	lib.mu.RLock()
	totals := lib.libraryStats
	lib.mu.RUnlock()
	stats := make([]LibraryStats, len(sources))
	for i, source := range sources {
		stats[i] = totals[source.ID]
		stats[i].ID, stats[i].Name, stats[i].Path = source.ID, source.Name, source.Path
	}
	return stats, nil
}

func (lib *Library) AddLibrary(name, path string, autoCollections bool) (Source, error) {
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
	// scanMu keeps the source list stable until the new library is committed.
	id, err := newLibraryID(rand.Reader, sources)
	if err != nil {
		return source, err
	}
	source = Source{ID: id, Name: name, Path: path, AutoCollections: autoCollections}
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

type LibraryPatch struct {
	Name            *string `json:"name"`
	AutoCollections *bool   `json:"autoCollections"`
}

func (lib *Library) UpdateLibrary(id string, patch LibraryPatch) (Source, error) {
	if patch.Name != nil {
		name := strings.TrimSpace(*patch.Name)
		if name == "" {
			return Source{}, ErrLibraryName
		}
		patch.Name = &name
	}
	// Serialize changes to the source list and its published eligibility.
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	var source Source
	err := lib.db.QueryRow(`UPDATE library_roots SET name=coalesce(?,name), auto_collections=coalesce(?,auto_collections)
        WHERE id=? RETURNING id,name,path,scan_hours,is_primary,auto_collections`, patch.Name, patch.AutoCollections, id).
		Scan(&source.ID, &source.Name, &source.Path, &source.ScanHours, &source.Primary, &source.AutoCollections)
	var constraint sqlite3.Error
	if errors.As(err, &constraint) && constraint.ExtendedCode == sqlite3.ErrConstraintUnique {
		return Source{}, ErrDuplicateLibraryName
	}
	if err == nil && patch.AutoCollections != nil {
		lib.mu.Lock()
		wasEnabled := !lib.excludedFromWorks[id]
		if wasEnabled != source.AutoCollections {
			lib.setWorkParticipation(source)
			lib.booksChanged("")
		}
		lib.mu.Unlock()
	}
	return source, err
}

// Called during initialization or under mu. Keep ordinary catalog and
// recommendation entries even for libraries without automatic collections.
func (lib *Library) setWorkParticipation(source Source) {
	if source.AutoCollections {
		delete(lib.excludedFromWorks, source.ID)
	} else {
		lib.excludedFromWorks[source.ID] = true
	}
}

var ErrScanHours = errors.New("无效的扫描频率")

func (lib *Library) SetLibraryScanHours(id string, hours int) error {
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
