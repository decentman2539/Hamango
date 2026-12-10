package catalog

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"time"

	"mangagopher/internal/archive"
	"mangagopher/internal/scan"
)

const analysisSchema = `CREATE TABLE IF NOT EXISTS archive_analysis (
 book_id TEXT PRIMARY KEY, path TEXT NOT NULL, relative TEXT NOT NULL,
 bytes INTEGER NOT NULL, modified_ns INTEGER NOT NULL, metadata TEXT NOT NULL
 ) WITHOUT ROWID;`

type cachedMetadata struct {
	Warning    string `json:",omitempty"`
	DocumentID string
	Stamp      string `json:",omitempty"`
	Version    int
	Info       archive.ComicInfo
}

const analysisWriteSQL = "INSERT OR REPLACE INTO archive_analysis VALUES(?,?,?,?,?,?)"

func cacheAnalysis(tx *sql.Tx, write *scanWrite, b Book) error {
	metadata, err := json.Marshal(cachedMetadata{Stamp: b.version.Stamp, Warning: b.metadataWarning, DocumentID: b.documentID, Version: b.analysisVersion, Info: b.ArchiveMetadata})
	if err != nil {
		return err
	}
	_, err = write.exec(tx, b.ID, b.Path, b.Source, b.Bytes, b.version.Modified.UnixNano(), metadata)
	return err
}

type restoredShelfEntry struct {
	search      string
	volumeKey   sql.NullString
	writerKey   string
	releaseDate string
}

func (lib *Library) restoreAnalysis() error {
	var count int
	if err := lib.db.QueryRow("SELECT count(*) FROM shelf").Scan(&count); err != nil {
		return err
	}
	rows, err := lib.db.Query(`SELECT s.id,s.search,s.volume_key,s.writer_key,s.release_date,s.library_id,s.series,s.pages,s.modified,coalesce(d.added,0),
 coalesce(v.digest,''),a.path,a.relative,a.bytes,a.modified_ns,a.metadata FROM shelf s
 LEFT JOIN volume_identity v ON v.id=s.id LEFT JOIN discovery d ON d.book_id=s.id LEFT JOIN archive_analysis a ON a.book_id=s.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	lib.books = make([]Book, 0, count)
	lib.byID = make(map[string]int, count)
	lib.restoredIndex = make(map[string]restoredShelfEntry, count)
	for rows.Next() {
		var b Book
		var indexed restoredShelfEntry
		var path, relative, metadata sql.NullString
		var size, modified sql.NullInt64
		if err := rows.Scan(&b.ID, &indexed.search, &indexed.volumeKey, &indexed.writerKey, &indexed.releaseDate, &b.LibraryID, &b.Series, &b.Pages, &b.Modified, &b.Added, &b.digest, &path, &relative, &size, &modified, &metadata); err != nil {
			return err
		}
		// Legacy shelf rows have no analysis and are refreshed or removed on the first scan.
		var cached cachedMetadata
		if metadata.Valid && json.Unmarshal([]byte(metadata.String), &cached) == nil {
			b.analysisVersion = cached.Version
			b.ArchiveMetadata = cached.Info
			b.metadataWarning = cached.Warning
			b.documentID = cached.DocumentID
			b.Path = filepath.Clean(path.String)
			b.Source = relative.String
			b.Bytes = size.Int64
			b.version = scan.File{Stamp: cached.Stamp, Relative: b.Source, Size: b.Bytes, Modified: time.Unix(0, modified.Int64).UTC()}
		}
		lib.restoredIndex[b.ID] = indexed
		lib.byID[b.ID] = len(lib.books)
		lib.books = append(lib.books, b)
	}
	return rows.Err()
}

func (lib *Library) backfillCreatorIndex() error {
	var migrated bool
	if err := lib.db.QueryRow("SELECT EXISTS(SELECT 1 FROM creator_index_migration WHERE version=1)").Scan(&migrated); err != nil || migrated {
		return err
	}
	tx, err := lib.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	writer := newBookIndexWriter()
	for _, book := range lib.books {
		info := book.ComicInfo
		if book.analysisVersion == 0 && book.Edits.Writer == nil {
			info.Writer = lib.restoredIndex[book.ID].writerKey
		}
		if err := writer.indexCreators(tx, book.ID, info.Creators()); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("INSERT INTO creator_index_migration(version) VALUES(1)"); err != nil {
		return err
	}
	return tx.Commit()
}
