package catalog

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/mattn/go-sqlite3"
)

func init() {
	sql.Register("catalog-sqlite3", &sqlite3.SQLiteDriver{ConnectHook: func(conn *sqlite3.SQLiteConn) error {
		// mmap_size is per connection. This caps the mapped address range,
		// not resident memory, and lets readers share the OS page cache.
		if _, err := conn.Exec("PRAGMA busy_timeout=5000; PRAGMA mmap_size=2147483648", nil); err != nil {
			return err
		}
		if err := conn.RegisterFunc("unicode_lower", strings.ToLower, true); err != nil {
			return err
		}
		if err := conn.RegisterFunc("file_name_key", func(relative string) string {
			return strings.ToLower(filepath.Base(relative))
		}, true); err != nil {
			return err
		}
		return conn.RegisterFunc("series_shuffle", func(seed string, library string, series string) []byte {
			key := sha256.Sum256([]byte(seed + "/" + library + "/" + series))
			return key[:]
		}, true)
	}})
}

type Tags struct {
	db, reads, queries *sql.DB
	recommendations    recommendationIndex
	filter             atomic.Pointer[tagIndex]
}

func (s *Tags) queryDB() *sql.DB {
	if s.queries != nil {
		return s.queries
	}
	return s.db
}

// OpenDatabase opens SQLite with the Unicode functions used by catalog queries.
func OpenDatabase(path string) (*sql.DB, error) {
	return openDatabase(path, "")
}

// OpenReadOnlyDatabase opens the same catalog file without write access.
func OpenReadOnlyDatabase(path string) (*sql.DB, error) {
	return openDatabase(path, "mode=ro")
}

func openDatabase(path, options string) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: absolute, RawQuery: options}
	return sql.Open("catalog-sqlite3", uri.String())
}

func OpenTags(path string) (*Tags, error) {
	return OpenTagsWithReader(path, nil)
}

// OpenTagsWithReader borrows the service's WAL pool for short interactive
// queries. Large shelf queries and tag index builds use the catalog connection.
func OpenTagsWithReader(path string, reads *sql.DB) (*Tags, error) {
	db, err := OpenDatabase(path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
 CREATE TABLE IF NOT EXISTS book_tags (
 book_id TEXT NOT NULL, tag TEXT NOT NULL,
 PRIMARY KEY(book_id,tag)
 ) WITHOUT ROWID;
 CREATE INDEX IF NOT EXISTS tags_by_name ON book_tags(tag,book_id);` + tagDictionarySchema + seriesMetadataSchema + tagChanges + workPrintSchema)
	if err == nil {
		err = migrateWorkPrints(db)
	}
	for _, column := range []struct{ name, definition string }{
		{"links", "TEXT NOT NULL DEFAULT '[]'"},
		{"alternate_titles", "TEXT NOT NULL DEFAULT '[]'"},
		{"reading_direction", "TEXT NOT NULL DEFAULT ''"},
		{"age_rating", "INTEGER CHECK(age_rating>=0)"},
		{"total_book_count", "INTEGER CHECK(total_book_count>0)"},
	} {
		if err != nil {
			break
		}
		var missing bool
		err = db.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM pragma_table_info('series_metadata') WHERE name=?)", column.name).Scan(&missing)
		if err == nil && missing {
			_, err = db.Exec("ALTER TABLE series_metadata ADD COLUMN " + column.name + " " + column.definition)
		}
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	queries := db
	if reads == nil {
		reads = db
	} else if path != "" && path != ":memory:" {
		if q, qErr := OpenReadOnlyDatabase(path); qErr == nil {
			limit := min(4, max(2, runtime.GOMAXPROCS(0)/2))
			q.SetMaxOpenConns(limit)
			q.SetMaxIdleConns(limit)
			if q.Ping() == nil {
				queries = q
			} else {
				q.Close()
			}
		}
	}
	return &Tags{db: db, reads: reads, queries: queries}, nil
}

func (s *Tags) Close() error {
	var err error
	if s.queries != nil && s.queries != s.db {
		err = s.queries.Close()
	}
	if dbErr := s.db.Close(); err == nil {
		err = dbErr
	}
	return err
}

func cleanTags(input []string) []string {
	tags := make([]string, 0, len(input))
	for _, tag := range input {
		if tag = strings.TrimSpace(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	slices.Sort(tags)
	return slices.Compact(tags)
}

func (s *Tags) Replace(id string, input []string) error {
	return s.writeTags(id, input, nil, true)
}

type TagChanges struct {
	Add    []string `json:"add"`
	Remove []string `json:"remove"`
}

func (s *Tags) ApplyChanges(id string, changes TagChanges) error {
	return s.writeTags(id, changes.Add, changes.Remove, false)
}

func (s *Tags) writeTags(id string, add, remove []string, replace bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	add, err = mappedTags(tx, add)
	if err != nil {
		return err
	}
	remove, err = mappedTags(tx, remove)
	if err != nil {
		return err
	}
	if replace {
		if _, err = tx.Exec("DELETE FROM book_tags WHERE book_id=?", id); err != nil {
			return err
		}
	} else {
		for _, tag := range remove {
			if _, err = tx.Exec("DELETE FROM book_tags WHERE book_id=? AND tag=?", id, tag); err != nil {
				return err
			}
		}
	}
	writer := scanWrite{query: insertTag}
	if _, err := addBookTags(tx, &writer, id, add); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.recommendations.invalidate(id)
	return nil
}

const insertTag = "INSERT OR IGNORE INTO book_tags(book_id,tag) VALUES(?,?)"

func addBookTags(tx *sql.Tx, writer *scanWrite, id string, tags []string) (int, error) {
	var count int
	for _, tag := range tags {
		result, err := writer.exec(tx, id, tag)
		if err != nil {
			return 0, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		count += int(n)
	}
	return count, nil
}

func (s *Tags) RemoveLibraryData(tx *sql.Tx, id string) error {
	for _, query := range []string{
		"DELETE FROM book_tags WHERE book_id IN (SELECT id FROM volume_identity WHERE library_id=?)",
		"DELETE FROM series_genres WHERE library_id=?",
		"DELETE FROM series_metadata WHERE library_id=?",
		"DELETE FROM series_covers WHERE library_id=?",
		"DELETE FROM series_artwork_candidates WHERE library_id=?",
		"DELETE FROM series_artwork WHERE library_id=?",
	} {
		if _, err := tx.Exec(query, id); err != nil {
			return err
		}
	}
	return nil
}

// VolumeTags returns saved tags for the requested volumes without scanning other books.
func (s *Tags) VolumeTags(ctx context.Context, ids []string) (map[string][]string, error) {
	result := make(map[string][]string)
	if len(ids) == 0 {
		return result, nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reads.QueryContext(ctx, `SELECT book_id,tag FROM book_tags
 WHERE book_id IN (SELECT value FROM json_each(?)) ORDER BY book_id,tag`, string(encoded))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, tag string
		if err := rows.Scan(&id, &tag); err != nil {
			return nil, err
		}
		result[id] = append(result[id], tag)
	}
	return result, rows.Err()
}
