package catalog

import (
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mattn/go-sqlite3"

	"hamango/internal/scan"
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
	var hasAutoCollections, hasHours, hasSchedule, hasLegacySearch, hasImageSearch bool
	if err := db.QueryRow(`SELECT max(name='auto_collections'),max(name='scan_hours'),max(name='scan_schedule'),max(name='image_search'),max(name='image_search_opt_in')
 FROM pragma_table_info('library_roots')`).Scan(&hasAutoCollections, &hasHours, &hasSchedule, &hasLegacySearch, &hasImageSearch); err != nil {
		return "", err
	}
	// The initial global schedule is independent of all old per-library plans.
	// Reopening a catalog must preserve an explicit global opt-out.
	if hasHours || hasSchedule || !hasAutoCollections || hasLegacySearch || !hasImageSearch {
		tx, err := db.Begin()
		if err != nil {
			return "", err
		}
		defer tx.Rollback()
		if hasHours {
			if _, err := tx.Exec("ALTER TABLE library_roots DROP COLUMN scan_hours"); err != nil {
				return "", err
			}
		}
		if hasSchedule {
			if _, err := tx.Exec("ALTER TABLE library_roots DROP COLUMN scan_schedule"); err != nil {
				return "", err
			}
		}
		if !hasAutoCollections {
			if _, err := tx.Exec("ALTER TABLE library_roots ADD COLUMN auto_collections INTEGER NOT NULL DEFAULT 1 CHECK(auto_collections IN (0,1))"); err != nil {
				return "", err
			}
		}
		// Neither the old global marker nor the inherited preview flags
		// represent an explicit choice under the per-library policy.
		if hasLegacySearch {
			if _, err := tx.Exec("ALTER TABLE library_roots DROP COLUMN image_search"); err != nil {
				return "", err
			}
		}
		if !hasImageSearch {
			if _, err := tx.Exec("ALTER TABLE library_roots ADD COLUMN image_search_opt_in INTEGER NOT NULL DEFAULT 0 CHECK(image_search_opt_in IN (0,1))"); err != nil {
				return "", err
			}
		}
		if err := tx.Commit(); err != nil {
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
	AutoCollections bool   `json:"autoCollections"`
	ImageSearch     bool   `json:"imageSearch"`
}

const sourceColumns = "id,name,path,is_primary,auto_collections,image_search_opt_in"

func readSource(row interface{ Scan(...any) error }) (Source, error) {
	var s Source
	err := row.Scan(&s.ID, &s.Name, &s.Path, &s.Primary, &s.AutoCollections, &s.ImageSearch)
	return s, err
}

func (lib *Library) Sources() ([]Source, error) {
	lib.sourceMu.RLock()
	defer lib.sourceMu.RUnlock()
	return lib.readSources()
}

func (lib *Library) readSources() ([]Source, error) {
	sources := []Source{}
	rows, err := lib.sourceReader.Query("SELECT " + sourceColumns + " FROM library_roots ORDER BY is_primary DESC,name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		s, err := readSource(rows)
		if err != nil {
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

var ErrLibraryPath = errors.New("请选择可读取的绝对目录")
var ErrLibraryOverlap = errors.New("书库名称重复或目录重叠")

// Standalone catalogs without a task runner use the normal scoped scan.
// A failed scan leaves the registered source available for a retry.
func (lib *Library) AddLibrary(name, path string, autoCollections bool, imageSearch ...bool) (Source, error) {
	jobs := lib.imageSearch.jobs
	source, _, err := lib.RegisterLibrary(jobs, name, path, autoCollections, len(imageSearch) == 1 && imageSearch[0])
	if err == nil && jobs == nil {
		_, err = lib.ScanLibrary(source.ID, false)
	}
	return source, err
}

// RegisterLibrary commits the source and its first scan together. The worker
// reads Sources after the collection and image settings have been published.
func (lib *Library) RegisterLibrary(jobs *scan.Jobs, name, path string, autoCollections, imageSearch bool) (Source, int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Source{}, 0, ErrLibraryName
	}
	if !filepath.IsAbs(path) {
		return Source{}, 0, ErrLibraryPath
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return Source{}, 0, ErrLibraryPath
	}
	// Opening "/." requires directory traversal and rules out files (including
	// FIFOs). Read one name to surface mount errors without walking the root.
	dir, err := os.Open(path + string(filepath.Separator) + ".")
	if err != nil {
		return Source{}, 0, ErrLibraryPath
	}
	info, err := dir.Stat()
	if err == nil {
		_, err = dir.Readdirnames(1)
	}
	dir.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return Source{}, 0, ErrLibraryPath
	}
	// No scanMu: an unrelated library may still be scanning archives.
	lib.sourceMu.Lock()
	defer lib.sourceMu.Unlock()
	sources, err := lib.readSources()
	if err != nil {
		return Source{}, 0, err
	}
	for _, existing := range sources {
		root, err := filepath.Abs(existing.Path)
		if err != nil {
			return Source{}, 0, err
		}
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			root = resolved
		}
		existingInfo, _ := os.Stat(root)
		if existing.Name == name || containsLibraryPath(root, path) || containsLibraryPath(path, root) ||
			hasDirectoryAncestor(path, existingInfo) || hasDirectoryAncestor(root, info) {
			return Source{}, 0, ErrLibraryOverlap
		}
	}
	id, err := newLibraryID(rand.Reader, sources)
	if err != nil {
		return Source{}, 0, err
	}
	source := Source{ID: id, Name: name, Path: path, AutoCollections: autoCollections, ImageSearch: imageSearch}
	const insert = "INSERT INTO library_roots(id,name,path,auto_collections,image_search_opt_in) VALUES(?,?,?,?,?)"
	var jobID int64
	if jobs == nil {
		_, err = lib.db.Exec(insert, id, name, path, autoCollections, imageSearch)
	} else {
		jobID, err = jobs.QueueFullWith(id, name, func(tx *sql.Tx) error {
			_, err := tx.Exec(insert, id, name, path, autoCollections, imageSearch)
			return err
		})
	}
	if err != nil {
		return Source{}, 0, err
	}
	lib.mu.Lock()
	lib.setWorkParticipation(source)
	lib.imageSearch.setLibrary(source)
	lib.version = strconv.FormatInt(time.Now().UnixNano(), 36)
	lib.mu.Unlock()
	return source, jobID, nil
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
	ImageSearch     *bool   `json:"imageSearch"`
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
	lib.sourceMu.Lock()
	defer lib.sourceMu.Unlock()
	source, err := readSource(lib.db.QueryRow(`UPDATE library_roots SET name=coalesce(?,name), auto_collections=coalesce(?,auto_collections),image_search_opt_in=coalesce(?,image_search_opt_in)
        WHERE id=? RETURNING `+sourceColumns, patch.Name, patch.AutoCollections, patch.ImageSearch, id))
	var constraint sqlite3.Error
	if errors.As(err, &constraint) && constraint.ExtendedCode == sqlite3.ErrConstraintUnique {
		return Source{}, ErrDuplicateLibraryName
	}
	if err == nil {
		lib.mu.Lock()
		wasEnabled := !lib.excludedFromWorks[id]
		if wasEnabled != source.AutoCollections {
			lib.setWorkParticipation(source)
			lib.booksChanged("")
		}
		start := lib.imageSearch.setLibrary(source) && source.ImageSearch
		lib.mu.Unlock()
		if start {
			lib.startImageScan(source)
		}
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

func (lib *Library) ScanSchedule() (scan.Plan, error) {
	var raw []byte
	if err := lib.sourceReader.QueryRow("SELECT plan FROM scan_schedule WHERE id=1").Scan(&raw); err != nil {
		return scan.Plan{}, err
	}
	var plan scan.Plan
	err := json.Unmarshal(raw, &plan)
	return plan, err
}

func (lib *Library) SetScanSchedule(plan scan.Plan) error {
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	_, err = lib.db.Exec(`INSERT INTO scan_schedule(id,plan) VALUES(1,?)
 ON CONFLICT(id) DO UPDATE SET plan=excluded.plan`, string(raw))
	return err
}
