package catalog

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"
)

const sourceMetadataSchema = `CREATE TABLE IF NOT EXISTS source_metadata (
 book_id TEXT PRIMARY KEY, updated TEXT NOT NULL, metadata_updated TEXT NOT NULL,
 fields TEXT NOT NULL, tags TEXT NOT NULL
 ) WITHOUT ROWID;`

type SourceMetadata struct {
	Updated         string       `json:"updated"`
	MetadataUpdated string       `json:"metadataUpdated"`
	Fields          MetadataEdit `json:"imported"`
}

func readSourceMetadata(db *sql.DB) (map[string]*SourceMetadata, error) {
	rows, err := db.Query("SELECT book_id,updated,metadata_updated,fields FROM source_metadata")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	imports := map[string]*SourceMetadata{}
	for rows.Next() {
		var id string
		var data []byte
		var meta SourceMetadata
		if err = rows.Scan(&id, &meta.Updated, &meta.MetadataUpdated, &data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &meta.Fields); err != nil {
			return nil, err
		}
		imports[id] = &meta
	}
	return imports, rows.Err()
}

// KomgaBook is the JSON Lines format produced by scripts/export_komga.py.
type KomgaBook struct {
	Library, Source                     string
	Bytes                               int64
	Added, Updated, MetadataUpdated     string
	ReleaseDate, Title, Number, Summary string
	Authors                             map[string][]string
	Tags                                []string
}

type KomgaReport struct {
	Records, Matched, Missing, Ambiguous, SizeMismatch int
	Changed, ReleaseDates, TaggedBooks, TagsAdded      int
	ExistingTagsTranslated                             int64
}

func (record KomgaBook) metadata() (SourceMetadata, int64, error) {
	// Komga writes its SQLite audit timestamps in UTC without a zone.
	var dates [3]time.Time
	for i, value := range []string{record.Added, record.Updated, record.MetadataUpdated} {
		stamp, err := time.Parse(time.DateTime, value)
		if err != nil {
			return SourceMetadata{}, 0, err
		}
		dates[i] = stamp
	}
	if record.ReleaseDate != "" {
		if date, err := time.Parse(time.DateOnly, record.ReleaseDate); err != nil || date.Year() < 1 {
			return SourceMetadata{}, 0, errors.New("无效的发行日期")
		}
	}
	field := func(value string) *string {
		if strings.TrimSpace(value) == "" {
			return nil
		}
		return &value
	}
	author := func(role string) *string { return field(strings.Join(record.Authors[role], ", ")) }
	return SourceMetadata{Updated: dates[1].Format(time.RFC3339Nano), MetadataUpdated: dates[2].Format(time.RFC3339Nano), Fields: MetadataEdit{
		ReleaseDate: field(record.ReleaseDate), Title: field(record.Title), Number: field(record.Number), Summary: field(record.Summary),
		Writer: author("writer"), Penciller: author("penciller"), Inker: author("inker"), Colorist: author("colorist"),
		Letterer: author("letterer"), CoverArtist: author("cover"), Editor: author("editor"),
	}}, dates[0].UnixMilli(), nil
}

type importKey struct{ library, source string }
type importTarget struct {
	id   string
	size int64
}

func importTargets(tx *sql.Tx) (map[importKey]importTarget, error) {
	rows, err := tx.Query(`SELECT l.name,a.relative,a.book_id,a.bytes FROM archive_analysis a
 JOIN shelf s ON s.id=a.book_id JOIN library_roots l ON s.library_id=l.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	targets := make(map[importKey]importTarget)
	for rows.Next() {
		var key importKey
		var target importTarget
		if err = rows.Scan(&key.library, &key.source, &target.id, &target.size); err != nil {
			return nil, err
		}
		if _, duplicate := targets[key]; duplicate {
			target.id = ""
		}
		targets[key] = target
	}
	return targets, rows.Err()
}

// ImportKomga is an offline catalog operation. Preview performs the same writes
// inside a rolled-back transaction. Never open an archive or update its mtime.
func ImportKomga(db *sql.DB, input io.Reader, dictionary []byte, apply bool) (KomgaReport, error) {
	var report KomgaReport
	tx, err := db.Begin()
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	if err := ensureShelfSchema(tx); err != nil {
		return report, err
	}
	if _, err = tx.Exec(tagDictionarySchema); err != nil {
		return report, err
	}
	targets, err := importTargets(tx)
	if err != nil {
		return report, err
	}
	if err = report.installTagDictionary(tx, dictionary); err != nil {
		return report, err
	}
	decoder := json.NewDecoder(input)
	pending := make(map[importKey]*KomgaBook)
	for {
		var row KomgaBook
		err = decoder.Decode(&row)
		if err == io.EOF {
			break
		}
		if err != nil {
			return report, err
		}
		report.Records++
		if row.Library == "" || !fs.ValidPath(row.Source) || row.Source == "." || row.Bytes <= 0 {
			return report, fmt.Errorf("第 %d 条记录缺少有效的卷册路径或大小", report.Records)
		}
		key := importKey{row.Library, row.Source}
		target, ok := targets[key]
		if !ok {
			report.Missing++
			continue
		}
		if previous, duplicate := pending[key]; duplicate || target.id == "" {
			if previous != nil {
				report.Ambiguous++
			}
			report.Ambiguous++
			pending[key] = nil
			continue
		}
		pending[key] = &row
	}
	index := newBookIndexWriter()
	tagWriter := scanWrite{query: insertTag}
	for key, row := range pending {
		if row == nil {
			continue
		}
		target := targets[key]
		if row.Bytes != target.size {
			report.SizeMismatch++
			continue
		}
		report.Matched++
		if row.ReleaseDate != "" {
			report.ReleaseDates++
		}
		if len(row.Tags) > 0 {
			report.TaggedBooks++
		}
		if err = report.importBook(tx, target.id, row, &index, &tagWriter); err != nil {
			return report, fmt.Errorf("卷册 %s: %w", target.id, err)
		}
	}
	if err = index.flush(tx); err != nil {
		return report, err
	}
	if !apply {
		return report, tx.Rollback()
	}
	return report, tx.Commit()
}

func (report *KomgaReport) importBook(tx *sql.Tx, id string, row *KomgaBook, index *bookIndexWriter, tagWriter *scanWrite) error {
	meta, added, err := row.metadata()
	if err != nil {
		return err
	}
	fields, err := json.Marshal(meta.Fields)
	if err != nil {
		return err
	}
	tags, err := mappedTags(tx, row.Tags)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(tags)
	if err != nil {
		return err
	}
	var book Book
	var archiveJSON, editJSON, oldTags []byte
	var oldFields, updated, edited string
	err = tx.QueryRow(`SELECT s.id,s.library_id,s.series,s.pages,s.modified,a.relative,a.metadata,d.added,
 coalesce(e.fields,'{}'),coalesce(m.updated,''),coalesce(m.metadata_updated,''),coalesce(m.fields,''),coalesce(m.tags,'[]')
 FROM shelf s JOIN archive_analysis a ON s.id=a.book_id JOIN discovery d ON s.id=d.book_id
 LEFT JOIN metadata_edits e ON e.book_id=s.id LEFT JOIN source_metadata m ON m.book_id=s.id WHERE s.id=?`, id).
		Scan(&book.ID, &book.LibraryID, &book.Series, &book.Pages, &book.Modified, &book.Source, &archiveJSON, &book.Added, &editJSON, &updated, &edited, &oldFields, &oldTags)
	if err != nil {
		return err
	}
	if book.Added == added && updated == meta.Updated && edited == meta.MetadataUpdated && oldFields == string(fields) && string(oldTags) == string(encoded) {
		return nil
	}
	var cache cachedMetadata
	if err = json.Unmarshal(archiveJSON, &cache); err != nil {
		return err
	}
	if err = json.Unmarshal(editJSON, &book.Edits); err != nil {
		return err
	}
	book.ArchiveMetadata = cache.Info
	book.SourceMetadata = &meta
	book.apply(book.Edits)
	// Merge newly supplied tags only. Preserve local additions and removals.
	var previous []string
	if err = json.Unmarshal(oldTags, &previous); err != nil {
		return err
	}
	// An updated dictionary may now recognize an old English tag. Compare
	// both snapshots with today's keys so local removals stay removed.
	if previous, err = mappedTags(tx, previous); err != nil {
		return err
	}
	seen := make(map[string]bool, len(previous))
	for _, tag := range previous {
		seen[tag] = true
	}
	fresh := tags[:0]
	for _, tag := range tags {
		if !seen[tag] {
			fresh = append(fresh, tag)
		}
	}
	n, err := addBookTags(tx, tagWriter, id, fresh)
	if err != nil {
		return err
	}
	report.TagsAdded += n
	if _, err = tx.Exec("INSERT OR REPLACE INTO source_metadata(book_id,updated,metadata_updated,fields,tags) VALUES(?,?,?,?,?)", id, meta.Updated, meta.MetadataUpdated, string(fields), string(encoded)); err != nil {
		return err
	}
	if book.Added != added {
		if _, err = tx.Exec("UPDATE discovery SET added=? WHERE book_id=?", added, id); err != nil {
			return err
		}
	}
	if err = index.queueBook(tx, book); err != nil {
		return err
	}
	report.Changed++
	return nil
}
