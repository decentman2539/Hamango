package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"mangagopher/internal/archive"
)

// Bare volume numbers and 第N卷 titles share the numeric series order.
const titleDigits = `CASE WHEN title GLOB '第*卷' THEN substr(title,2,length(title)-2) ELSE title END`
const volumeDigits = `CASE WHEN (` + titleDigits + `) <> '' AND (` + titleDigits + `) NOT GLOB '*[^0-9]*'
 THEN ltrim((` + titleDigits + `),'0') END`
const volumeSortKey = `coalesce(volume_key, CASE WHEN (` + volumeDigits + `) IS NOT NULL THEN printf('%020d',length(` + volumeDigits + `)) || (` + volumeDigits + `) || '.' END)`
const volumeOrder = `(` + volumeSortKey + `) IS NULL,` + volumeSortKey + `,title,id`

// Keep totals in the same transaction as the shelf, including batch scans and
// offline imports. Empty libraries need no row.
const shelfTotalSQL = "SELECT coalesce(sum(books),0) FROM shelf_totals"
const addShelfVolume = `
 INSERT INTO shelf_totals(library_id,books) VALUES(NEW.library_id,1)
 ON CONFLICT(library_id) DO UPDATE SET books=books+1;`
const removeShelfVolume = `
 UPDATE shelf_totals SET books=books-1 WHERE library_id=OLD.library_id;
 DELETE FROM shelf_totals WHERE library_id=OLD.library_id AND books=0;`
const shelfTotalsSchema = `
 CREATE TABLE IF NOT EXISTS shelf_totals (
 library_id TEXT PRIMARY KEY, books INTEGER NOT NULL CHECK(books>=0)) WITHOUT ROWID;
 CREATE TRIGGER IF NOT EXISTS shelf_total_insert AFTER INSERT ON shelf
 BEGIN` + addShelfVolume + ` END;
 CREATE TRIGGER IF NOT EXISTS shelf_total_delete AFTER DELETE ON shelf
 BEGIN` + removeShelfVolume + ` END;
 CREATE TRIGGER IF NOT EXISTS shelf_total_move AFTER UPDATE OF library_id ON shelf
 WHEN OLD.library_id<>NEW.library_id
 BEGIN` + removeShelfVolume + addShelfVolume + ` END;`

// Legacy series links can address root books. A directory takes precedence
// only when both names exist, independently of the current shelf filters.
const shelfSchema = identitySchema + sourceMetadataSchema + `CREATE TABLE IF NOT EXISTS shelf (
 id TEXT PRIMARY KEY, library_id TEXT NOT NULL, series TEXT NOT NULL,
 title TEXT NOT NULL, search TEXT NOT NULL, pages INTEGER NOT NULL, modified TEXT NOT NULL, volume_key TEXT, writer_key TEXT NOT NULL DEFAULT '', release_date TEXT NOT NULL DEFAULT '', loose INTEGER NOT NULL DEFAULT 0
 ) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS book_creators (
 book_id TEXT NOT NULL, role TEXT NOT NULL, name_key TEXT NOT NULL, name TEXT NOT NULL,
 PRIMARY KEY(book_id,role,name_key)) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS creator_index_migration (version INTEGER PRIMARY KEY);
 CREATE INDEX IF NOT EXISTS book_creators_by_role ON book_creators(role,name_key,book_id);
 CREATE TRIGGER IF NOT EXISTS shelf_delete_creators AFTER DELETE ON shelf
 BEGIN DELETE FROM book_creators WHERE book_id=OLD.id; END;
 CREATE INDEX IF NOT EXISTS shelf_by_library ON shelf(library_id,series,title,id);
 CREATE INDEX IF NOT EXISTS shelf_by_kind ON shelf(library_id,loose);
 CREATE VIEW IF NOT EXISTS loose_books AS SELECT id FROM shelf WHERE loose=1;
 CREATE VIEW IF NOT EXISTS series_members AS
 SELECT * FROM shelf s WHERE s.loose=0 OR NOT EXISTS (
 SELECT 1 FROM shelf other WHERE other.library_id=s.library_id AND other.series=s.series
 AND other.loose=0);
 CREATE INDEX IF NOT EXISTS shelf_by_writer ON shelf(library_id,writer_key);
 CREATE INDEX IF NOT EXISTS shelf_by_title ON shelf(library_id,title,id);
 DROP INDEX IF EXISTS shelf_by_volume;
 DROP INDEX IF EXISTS shelf_by_volume_number;
 CREATE INDEX IF NOT EXISTS shelf_by_effective_volume ON shelf(library_id,series,` + volumeOrder + `);` + shelfTotalsSchema

func initializeShelf(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureShelfSchema(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// The offline importer also writes the shelf. Keep migrations in its transaction
// so a preview or a failed import leaves the original schema intact.
func ensureShelfSchema(tx *sql.Tx) error {
	var needsKind, needsTotals bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('shelf'))
 AND NOT EXISTS(SELECT 1 FROM pragma_table_info('shelf') WHERE name='loose'),
 NOT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='shelf_totals')`).Scan(&needsKind, &needsTotals); err != nil {
		return err
	}
	if needsKind {
		if _, err := tx.Exec(identitySchema + `DROP VIEW IF EXISTS series_members;
 DROP VIEW IF EXISTS loose_books;
 ALTER TABLE shelf ADD COLUMN loose INTEGER NOT NULL DEFAULT 0;
 UPDATE shelf SET loose=1 WHERE id IN (SELECT id FROM volume_identity WHERE source<>'' AND instr(source,'/')=0);`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(shelfSchema); err != nil {
		return err
	}
	if needsTotals {
		// Both indexes can cover this query. Avoid reading every book title.
		_, err := tx.Exec(`INSERT INTO shelf_totals(library_id,books)
 SELECT library_id,count(*) FROM shelf INDEXED BY shelf_by_kind GROUP BY library_id`)
		return err
	}
	return nil
}

func writerKey(writer string) string { return strings.ToLower(strings.TrimSpace(writer)) }

func searchText(b Book) string {
	return strings.ToLower(strings.TrimSpace(b.Title + " " + b.Series + " " + b.Writer))
}

// Prefix the integer with its digit count so SQLite compares decimals exactly.
func volumeKey(number string) sql.NullString {
	integer, fraction, decimal := strings.Cut(strings.TrimSpace(number), ".")
	if integer == "" || (decimal && fraction == "") {
		return sql.NullString{}
	}
	for _, part := range []string{integer, fraction} {
		for i := range len(part) {
			if part[i] < '0' || part[i] > '9' {
				return sql.NullString{}
			}
		}
	}
	integer = strings.TrimLeft(integer, "0")
	return sql.NullString{String: fmt.Sprintf("%020d%s.%s", len(integer), integer, strings.TrimRight(fraction, "0")), Valid: true}
}

const shelfBatchSize = 64
const shelfInsert = `INSERT INTO shelf(id,library_id,series,title,search,pages,modified,volume_key,writer_key,release_date,loose) VALUES`
const shelfRow = "(?,?,?,?,?,?,?,?,?,?,?)"

// REPLACE can suppress delete triggers, counting a metadata edit as a new book.
const shelfUpdate = ` ON CONFLICT(id) DO UPDATE SET
 library_id=excluded.library_id,series=excluded.series,title=excluded.title,search=excluded.search,
 pages=excluded.pages,modified=excluded.modified,volume_key=excluded.volume_key,
 writer_key=excluded.writer_key,release_date=excluded.release_date,loose=excluded.loose`

func shelfInsertSQL(rows int) string {
	return shelfInsert + strings.Repeat(shelfRow+",", rows-1) + shelfRow + shelfUpdate
}

var shelfBatchSQL = shelfInsertSQL(shelfBatchSize)

type bookIndexWriter struct {
	shelf, deleteCreators, insertCreator scanWrite
	rows                                 int
	args                                 []any
}

func newBookIndexWriter() bookIndexWriter {
	return bookIndexWriter{
		shelf:          scanWrite{query: shelfBatchSQL},
		deleteCreators: scanWrite{query: "DELETE FROM book_creators WHERE book_id=?"},
		insertCreator:  scanWrite{query: "INSERT INTO book_creators(book_id,role,name_key,name) VALUES(?,?,?,?)"},
	}
}

func indexBook(tx *sql.Tx, b Book) error {
	writer := newBookIndexWriter()
	if err := writer.queueBook(tx, b); err != nil {
		return err
	}
	return writer.flush(tx)
}

// Batch the shelf writes so SQLite can share a statement journal across rows
// with triggers. Flush the final partial batch before committing the transaction.
func (w *bookIndexWriter) queueBook(tx *sql.Tx, b Book) error {
	if err := w.indexCreators(tx, b.ID, b.Creators()); err != nil {
		return err
	}
	w.args = append(w.args, b.ID, b.LibraryID, b.Series, b.Title, searchText(b), b.Pages, b.Modified, volumeKey(b.Number), writerKey(b.Writer), b.ReleaseDate, b.Source != "" && !strings.Contains(b.Source, "/"))
	w.rows++
	if w.rows == shelfBatchSize {
		return w.flush(tx)
	}
	return nil
}

func (w *bookIndexWriter) flush(tx *sql.Tx) error {
	if w.rows == 0 {
		return nil
	}
	var err error
	if w.rows == shelfBatchSize {
		_, err = w.shelf.exec(tx, w.args...)
	} else {
		_, err = tx.Exec(shelfInsertSQL(w.rows), w.args...)
	}
	w.rows, w.args = 0, w.args[:0]
	return err
}

func (w *bookIndexWriter) indexCreators(tx *sql.Tx, id string, creators []archive.Creator) error {
	if _, err := w.deleteCreators.exec(tx, id); err != nil {
		return err
	}
	for _, creator := range creators {
		if _, err := w.insertCreator.exec(tx, id, creator.Role, writerKey(creator.Name), creator.Name); err != nil {
			return err
		}
	}
	return nil
}

var ErrReadState = errors.New("无效阅读状态")

var ErrShelfFormat = errors.New("无效文件格式")

var ErrReleaseYear = errors.New("无效发行年份")

var ErrShelfSort = errors.New("无效书架排序")

var shelfFormats = map[string][]string{
	"zip":  {".zip", ".cbz"},
	"rar":  {".rar", ".cbr"},
	"pdf":  {".pdf"},
	"epub": {".epub"},
}

func shelfFormat(source string) string {
	ext := strings.ToLower(path.Ext(source))
	for format, extensions := range shelfFormats {
		if slices.Contains(extensions, ext) {
			return format
		}
	}
	return ""
}

type ShelfFilter struct {
	Mixed            bool
	SeriesStatuses   []string
	Complete         string
	Initial          string
	SeriesReadStates []string
	AgeRating        string
	ReleaseYears     []string
	Language         string
	Publisher        string
	AnyPublishers    []string
	AnyGenres        []string
	Sort             string
	Format           string
	PageImagesOnly   bool
	AnyCreators      []archive.Creator
	Writer           string
	UserID           int64
	IncludeProgress  bool
	States           []string
	ExcludeList      int64
	CollectionID     int64
	ReadListID       int64
	Libraries        []string
	AnyTags          []string
	Tags             []string
	ExcludedTags     []string
	Search, Series   string
	Limit, Offset    int
}
type ShelfItem struct {
	Completed bool   `json:"completed,omitempty"`
	Source    string `json:"source,omitempty"`
	ID        string `json:"id"`
	LibraryID string `json:"libraryId"`
	Title     string `json:"title"`
	Series    string `json:"series"`
	Pages     int    `json:"pages"`
	Modified  string `json:"modified"`
}
type ShelfPage struct {
	Items []ShelfItem `json:"items"`
	Total int         `json:"total"`
}

func libraryFilter(libraries []string) (string, []any) {
	if len(libraries) == 0 {
		return "0", nil
	}
	args := make([]any, len(libraries))
	for i, id := range libraries {
		args[i] = id
	}
	return "library_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(args)), ",") + ")", args
}

const completedVolume = "EXISTS(SELECT 1 FROM progress r WHERE r.book_id=shelf.id AND r.user_id=? AND r.page>=shelf.pages)"
const updatedTime = "julianday(coalesce((SELECT updated FROM source_metadata WHERE book_id=shelf.id),shelf.modified))"

func (s *Tags) Shelf(ctx context.Context, q ShelfFilter) (ShelfPage, error) {
	result := ShelfPage{Items: []ShelfItem{}}
	if q.Limit < 1 || q.Limit > 100 || q.Offset < 0 {
		return result, errors.New("invalid pagination")
	}
	order := "library_id,series," + volumeOrder
	switch q.Sort {
	case "", "series":
	case "title":
		order = "title,id"
	case "title-desc":
		order = "title DESC,id"
	case "newest":
		order = "(SELECT added FROM discovery WHERE book_id=shelf.id) DESC,title,id"
	case "oldest":
		order = "(SELECT added FROM discovery WHERE book_id=shelf.id),title,id"
	case "release-asc":
		order = "nullif(release_date,'') ASC NULLS LAST,title,id"
	case "release-desc":
		order = "nullif(release_date,'') DESC NULLS LAST,title,id"
	case "file-name-asc":
		order = "(SELECT file_name_key(relative) FROM archive_analysis WHERE book_id=shelf.id) ASC NULLS LAST,title,id"
	case "file-name-desc":
		order = "(SELECT file_name_key(relative) FROM archive_analysis WHERE book_id=shelf.id) DESC NULLS LAST,title,id"
	case "file-size-asc":
		order = "(SELECT bytes FROM archive_analysis WHERE book_id=shelf.id) ASC NULLS LAST,title,id"
	case "file-size-desc":
		order = "(SELECT bytes FROM archive_analysis WHERE book_id=shelf.id) DESC NULLS LAST,title,id"
	case "pages-asc":
		order = "pages,title,id"
	case "pages-desc":
		order = "pages DESC,title,id"
	case "updated-asc":
		order = updatedTime + " ASC NULLS LAST,title,id"
	case "updated-desc":
		order = updatedTime + " DESC NULLS LAST,title,id"
	case "read-asc":
		order = "nullif(p.read_at,0) ASC NULLS LAST,title,id"
	case "read-desc":
		order = "nullif(p.read_at,0) DESC NULLS LAST,title,id"
	default:
		return result, ErrShelfSort
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	return shelfPage(ctx, tx, q, order)
}

func shelfPage(ctx context.Context, tx *sql.Tx, q ShelfFilter, order string) (ShelfPage, error) {
	result := ShelfPage{Items: []ShelfItem{}}
	selection, err := shelfSelection(ctx, tx, q)
	if err != nil {
		return result, err
	}
	var total *sql.Row
	if selection.librariesOnly {
		scope, args := libraryFilter(q.Libraries)
		total = tx.QueryRowContext(ctx, shelfTotalSQL+" WHERE "+scope, args...)
	} else {
		total = tx.QueryRowContext(ctx, "SELECT COUNT(*)"+selection.clause, selection.args...)
	}
	if err := total.Scan(&result.Total); err != nil {
		return result, err
	}
	if q.Offset >= result.Total {
		return result, nil
	}
	args := selection.args
	completed := "0"
	if q.IncludeProgress {
		completed = completedVolume
		args = append([]any{q.UserID}, args...)
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+cardColumns+","+completed+selection.clause+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(args, q.Limit, q.Offset)...)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var b ShelfItem
		if err := rows.Scan(&b.ID, &b.LibraryID, &b.Title, &b.Series, &b.Pages, &b.Modified, &b.Completed); err != nil {
			return result, err
		}
		result.Items = append(result.Items, b)
	}
	return result, rows.Err()
}

// Keep the library scope separate from the predicates that restrict membership.
// A progress join used only for sorting does not change the number of books.
type shelfQuery struct {
	clause        string
	args          []any
	librariesOnly bool
}

func shelfSelection(ctx context.Context, tx *sql.Tx, q ShelfFilter) (shelfQuery, error) {
	scope, args := libraryFilter(q.Libraries)
	from := " FROM shelf"
	if q.Series != "" {
		from = " FROM series_members shelf"
	}
	where := ""
	if len(q.States) > 0 || IsReadTimeSort(q.Sort) {
		from += " LEFT JOIN progress p ON p.book_id=shelf.id AND p.user_id=?"
		args = append([]any{q.UserID}, args...)
	}
	if len(q.States) > 0 {
		conditions := make([]string, 0, len(q.States))
		for _, state := range q.States {
			switch state {
			case "unread":
				conditions = append(conditions, "p.page IS NULL")
			case "reading":
				conditions = append(conditions, "p.page < shelf.pages")
			case "read":
				conditions = append(conditions, "p.page >= shelf.pages")
			default:
				return shelfQuery{}, ErrReadState
			}
		}
		where += " AND (" + strings.Join(conditions, " OR ") + ")"
	}
	if len(q.SeriesReadStates) > 0 {
		conditions := make([]string, 0, len(q.SeriesReadStates))
		for _, state := range q.SeriesReadStates {
			switch state {
			case "unread":
				conditions = append(conditions, "count(position.page)=0")
			case "reading":
				conditions = append(conditions, "count(position.page)>0 AND count(CASE WHEN position.page>=volume.pages THEN 1 END)<count(*)")
			case "read":
				conditions = append(conditions, "count(CASE WHEN position.page>=volume.pages THEN 1 END)=count(*)")
			default:
				return shelfQuery{}, ErrReadState
			}
		}
		libraries, libraryArgs := libraryFilter(q.Libraries)
		where += ` AND (shelf.library_id,shelf.series) IN (
 SELECT volume.library_id,volume.series FROM shelf volume
 LEFT JOIN progress position ON position.book_id=volume.id AND position.user_id=?
 WHERE ` + libraries + ` GROUP BY volume.library_id,volume.series HAVING (` + strings.Join(conditions, ") OR (") + `))`
		args = append(args, q.UserID)
		args = append(args, libraryArgs...)
	}

	if q.CollectionID > 0 {
		where += ` AND (shelf.library_id,shelf.series) IN (
 SELECT json_extract(member.value,'$.libraryId'),json_extract(member.value,'$.series')
 FROM collections c JOIN json_each(c.books) member WHERE c.id=?)`
		args = append(args, q.CollectionID)
	}
	if q.ReadListID > 0 {
		where += " AND shelf.id IN (SELECT member.value FROM readlists l JOIN json_each(l.books) member WHERE l.id=?)"
		args = append(args, q.ReadListID)
	}
	if q.ExcludeList > 0 {
		where += " AND id NOT IN (SELECT member.value FROM readlists l JOIN json_each(l.books) member WHERE l.id=?)"
		args = append(args, q.ExcludeList)
	}
	if q.Series != "" {
		where += " AND series=?"
		args = append(args, q.Series)
	}
	for _, field := range []struct{ column, value string }{{"publisher", q.Publisher}, {"language", q.Language}} {
		if value := strings.ToLower(strings.TrimSpace(field.value)); value != "" {
			where += " AND (shelf.library_id,shelf.series) IN (SELECT library_id,series FROM series_metadata WHERE unicode_lower(trim(" + field.column + "))=?)"
			args = append(args, value)
		}
	}
	if len(q.AnyPublishers) > 0 {
		where += " AND (shelf.library_id,shelf.series) IN (SELECT library_id,series FROM series_metadata WHERE unicode_lower(trim(publisher)) IN (" + strings.TrimSuffix(strings.Repeat("?,", len(q.AnyPublishers)), ",") + "))"
		for _, name := range q.AnyPublishers {
			args = append(args, strings.ToLower(strings.TrimSpace(name)))
		}
	}

	if len(q.AnyGenres) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(q.AnyGenres)), ",")
		where += " AND (shelf.library_id,shelf.series) IN (SELECT library_id,series FROM series_genres WHERE genre_key IN (" + placeholders + "))"
		for _, name := range q.AnyGenres {
			args = append(args, strings.ToLower(strings.TrimSpace(name)))
		}
	}

	if len(q.ReleaseYears) > 100 {
		return shelfQuery{}, ErrReleaseYear
	}
	if len(q.ReleaseYears) > 0 {
		for _, value := range q.ReleaseYears {
			year, err := strconv.Atoi(value)
			if err != nil || year < 1 || year > 9999 || fmt.Sprintf("%04d", year) != value {
				return shelfQuery{}, ErrReleaseYear
			}
			args = append(args, value)
		}
		where += " AND substr(release_date,1,4) IN (" + strings.TrimSuffix(strings.Repeat("?,", len(q.ReleaseYears)), ",") + ")"
	}
	if q.AgeRating == "unrated" {
		where += " AND (shelf.library_id,shelf.series) NOT IN (SELECT library_id,series FROM series_metadata WHERE age_rating IS NOT NULL)"
	} else if q.AgeRating != "" {
		rating, err := strconv.Atoi(q.AgeRating)
		if err != nil || rating < 0 {
			return shelfQuery{}, ErrSeriesAgeRating
		}
		where += " AND (shelf.library_id,shelf.series) IN (SELECT library_id,series FROM series_metadata WHERE age_rating=?)"
		args = append(args, rating)
	}
	initialName := "shelf.series"
	if q.Mixed {
		initialName = mixedName
	}
	if q.Initial == "#" {
		where += " AND substr(" + initialName + ",1,1) NOT GLOB '[A-Za-z]'"
	} else if q.Initial != "" {
		where += " AND upper(substr(" + initialName + ",1,1))=?"
		args = append(args, q.Initial)
	}

	if q.Complete != "" {
		where += ` AND (shelf.library_id,shelf.series) IN (SELECT m.library_id,m.series FROM series_metadata m
		WHERE m.total_book_count IS NOT NULL
		AND (m.total_book_count=(SELECT count(*) FROM shelf volumes WHERE volumes.library_id=m.library_id AND volumes.series=m.series))=?)`
		args = append(args, q.Complete == "true")
	}

	if len(q.SeriesStatuses) > 0 {
		statuses := make(map[string]bool)
		placeholders := make([]string, 0, 4)
		for _, status := range q.SeriesStatuses {
			if !validSeriesStatus(status) {
				return shelfQuery{}, ErrSeriesStatus
			}
			if !statuses[status] {
				statuses[status] = true
				placeholders = append(placeholders, "?")
				args = append(args, status)
			}
		}
		where += " AND (shelf.library_id,shelf.series) IN (SELECT library_id,series FROM series_metadata WHERE status IN (" + strings.Join(placeholders, ",") + "))"
	}
	if q.Search != "" {
		term := strings.ToLower(q.Search)
		if len(q.Libraries) == 1 {
			// The outer shelf filter already fixes the library for this search.
			where += " AND (instr(search,?)>0 OR shelf.series IN (SELECT series FROM (" + seriesAliasMatches + " AND m.library_id=?)))"
			args = append(args, term, term, q.Libraries[0])
		} else {
			where += " AND (instr(search,?)>0 OR (shelf.library_id,shelf.series) IN (" + seriesAliasMatches + "))"
			args = append(args, term, term)
		}
	}
	if len(q.AnyCreators) > 0 {
		pairs := strings.TrimSuffix(strings.Repeat("(?,?),", len(q.AnyCreators)), ",")
		where += " AND shelf.id IN (SELECT book_id FROM book_creators WHERE (role,name_key) IN (VALUES " + pairs + "))"
		for _, creator := range q.AnyCreators {
			args = append(args, creator.Role, writerKey(creator.Name))
		}
	}

	if writer := writerKey(q.Writer); writer != "" {
		where += " AND (writer_key=? OR shelf.id IN (SELECT book_id FROM book_creators WHERE role='writer' AND name_key=?))"
		args = append(args, writer, writer)
	}
	if q.PageImagesOnly {
		where += " AND NOT EXISTS (SELECT 1 FROM volume_identity WHERE id=shelf.id AND lower(source) GLOB '*.epub')"
	}

	if q.Format != "" {
		extensions, valid := shelfFormats[q.Format]
		if !valid {
			return shelfQuery{}, ErrShelfFormat
		}
		matches := make([]string, 0, len(extensions))
		for _, extension := range extensions {
			matches = append(matches, "lower(source) GLOB ?")
			args = append(args, "*"+extension)
		}
		where += " AND EXISTS (SELECT 1 FROM volume_identity WHERE id=shelf.id AND (" + strings.Join(matches, " OR ") + "))"
	}
	spansPage := func(tag string) (bool, error) {
		var more bool
		err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM book_tags WHERE tag=? LIMIT 1 OFFSET ?)", tag, q.Limit).Scan(&more)
		return more, err
	}
	if len(q.AnyTags) > 0 {
		tags, err := mappedTags(tx, q.AnyTags)
		if err != nil {
			return shelfQuery{}, err
		}
		if len(tags) == 0 {
			where += " AND 0"
		} else {
			where += " AND shelf.id IN (SELECT book_id FROM book_tags WHERE tag IN (" + strings.TrimSuffix(strings.Repeat("?,", len(tags)), ",") + "))"
			for _, tag := range tags {
				args = append(args, tag)
			}
		}
	}

	tags, err := mappedTags(tx, q.Tags)
	if err != nil {
		return shelfQuery{}, err
	}
	if len(tags) > 1 {
		// Start with the smallest posting list. Each remaining membership check
		// uses the (book_id,tag) primary key.
		seed := 0
		smallest := int64(-1)
		for i, tag := range tags {
			var count int64
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM book_tags WHERE tag=?", tag).Scan(&count); err != nil {
				return shelfQuery{}, err
			}
			if count == 0 {
				return shelfQuery{clause: " FROM shelf WHERE 0"}, nil
			}
			if smallest < 0 || count < smallest {
				smallest, seed = count, i
			}
		}
		from = " FROM book_tags seed CROSS JOIN" + strings.TrimPrefix(from, " FROM")
		where += " AND seed.tag=? AND shelf.id=seed.book_id"
		args = append(args, tags[seed])
		for i, tag := range tags {
			if i != seed {
				where += " AND EXISTS (SELECT 1 FROM book_tags other WHERE other.book_id=seed.book_id AND other.tag=?)"
				args = append(args, tag)
			}
		}
	} else if len(tags) == 1 {
		// A tag that fits on one page is cheaper to read from the tag index.
		// For common tags SQLite can walk the shelf in the requested order.
		more, err := spansPage(tags[0])
		if err != nil {
			return shelfQuery{}, err
		}
		if more {
			where += " AND id IN (SELECT book_id FROM book_tags WHERE tag=?)"
		} else {
			from = " FROM book_tags seed CROSS JOIN" + strings.TrimPrefix(from, " FROM")
			where += " AND seed.tag=? AND shelf.id=seed.book_id"
		}
		args = append(args, tags[0])
	}
	excluded, err := mappedTags(tx, q.ExcludedTags)
	if err != nil {
		return shelfQuery{}, err
	}
	for _, tag := range excluded {
		more, err := spansPage(tag)
		if err != nil {
			return shelfQuery{}, err
		}
		if more {
			where += " AND NOT EXISTS (SELECT 1 FROM book_tags excluded WHERE excluded.book_id=shelf.id AND excluded.tag=?)"
		} else {
			where += " AND shelf.id NOT IN (SELECT book_id FROM book_tags WHERE tag=?)"
		}
		args = append(args, tag)
	}
	return shelfQuery{clause: from + " WHERE " + scope + where, args: args, librariesOnly: where == ""}, nil
}

func (s *Tags) ShelfCreators(ctx context.Context, libraries []string, series string) ([]archive.Creator, error) {
	scope, args := libraryFilter(libraries)
	if series != "" {
		scope += " AND series=?"
		args = append(args, series)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.role,min(c.name) FROM book_creators c
 JOIN shelf s ON s.id=c.book_id WHERE `+scope+`
 GROUP BY c.role,c.name_key ORDER BY c.role,c.name_key`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []archive.Creator{}
	for rows.Next() {
		var creator archive.Creator
		if err := rows.Scan(&creator.Role, &creator.Name); err != nil {
			return nil, err
		}
		items = append(items, creator)
	}
	return items, rows.Err()
}

func (s *Tags) WriterSuggestions(ctx context.Context, libraries []string, series, term string) ([]string, error) {
	items := []string{}
	term = writerKey(term)
	if term == "" {
		return items, nil
	}
	scope, args := libraryFilter(libraries)
	if series != "" {
		scope += " AND series=?"
		args = append(args, series)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT c.name_key FROM book_creators c JOIN shelf s ON s.id=c.book_id WHERE `+scope+` AND c.role='writer' AND instr(c.name_key,?)>0 ORDER BY c.name_key LIMIT 12`, append(args, term)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var writer string
		if err := rows.Scan(&writer); err != nil {
			return nil, err
		}
		items = append(items, writer)
	}
	return items, rows.Err()
}

func (s *Tags) PublisherSuggestions(ctx context.Context, libraries []string, series, term string) ([]string, error) {
	return s.seriesMetadataOptions(ctx, libraries, series, "publisher", term, " LIMIT 12")
}

func (s *Tags) ShelfPublishers(ctx context.Context, libraries []string) ([]string, error) {
	return s.seriesMetadataOptions(ctx, libraries, "", "publisher", "", "")
}

func (s *Tags) ShelfLanguages(ctx context.Context, libraries []string, series string) ([]string, error) {
	return s.seriesMetadataOptions(ctx, libraries, series, "language", "", "")
}

func (s *Tags) seriesMetadataOptions(ctx context.Context, libraries []string, series, column, term, limit string) ([]string, error) {
	items := []string{}
	term = strings.ToLower(strings.TrimSpace(term))
	scope, args := libraryFilter(libraries)
	if series != "" {
		scope += " AND series=?"
		args = append(args, series)
	}
	value := "trim(" + column + ")"
	key := "unicode_lower(" + value + ")"
	rows, err := s.db.QueryContext(ctx, `SELECT min(`+value+`) FROM series_metadata m WHERE `+scope+`
 AND `+value+`<>'' AND instr(`+key+`,?)>0
 AND EXISTS (SELECT 1 FROM shelf s WHERE s.library_id=m.library_id AND s.series=m.series)
 GROUP BY `+key+` ORDER BY `+key+limit, append(args, term)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		items = append(items, name)
	}
	return items, rows.Err()
}

func (s *Tags) ShelfGenres(ctx context.Context, libraries []string, series string) ([]string, error) {
	items := []string{}
	scope, args := libraryFilter(libraries)
	if series != "" {
		scope += " AND series=?"
		args = append(args, series)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT min(g.name) FROM series_genres g WHERE `+scope+`
 AND EXISTS (SELECT 1 FROM shelf s WHERE s.library_id=g.library_id AND s.series=g.series)
 GROUP BY g.genre_key ORDER BY g.genre_key`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		items = append(items, name)
	}
	return items, rows.Err()
}

func (s *Tags) ShelfAgeRatings(ctx context.Context, libraries []string, series string) ([]string, error) {
	scope, args := libraryFilter(libraries)
	if series != "" {
		scope += " AND series=?"
		args = append(args, series)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT age_rating
 FROM (SELECT DISTINCT library_id,series FROM shelf WHERE `+scope+`) AS visible_series
 LEFT JOIN series_metadata USING(library_id,series) ORDER BY age_rating`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	options := []string{}
	for rows.Next() {
		var rating sql.NullInt64
		if err := rows.Scan(&rating); err != nil {
			return nil, err
		}
		if rating.Valid {
			options = append(options, strconv.FormatInt(rating.Int64, 10))
		} else {
			options = append(options, "unrated")
		}
	}
	return options, rows.Err()
}

type TagPage struct {
	Items   []string          `json:"items"`
	Counts  map[string]int    `json:"counts"`
	Aliases map[string]string `json:"aliases,omitempty"`
	HasMore bool              `json:"hasMore"`
}

func tagScope(libraries []string, series string) (string, []any) {
	scope, libraryArgs := libraryFilter(libraries)
	if series != "" {
		scope += " AND series=?"
		libraryArgs = append(libraryArgs, series)
	}
	return scope, libraryArgs
}

func (s *Tags) PopularTags(ctx context.Context, libraries []string, series, after string, limit int) (TagPage, error) {
	scope, args := tagScope(libraries, series)
	// Count visible memberships first. The cursor must use this same scope,
	// even when a tag has a different rank in another library.
	query := `WITH visible AS MATERIALIZED (
 SELECT t.tag, count(*) AS books FROM shelf CROSS JOIN book_tags t ON t.book_id=shelf.id
 WHERE ` + scope + ` GROUP BY t.tag
 ) SELECT tag,books FROM visible`
	if after != "" {
		query += " WHERE (-books,tag) > (SELECT -books,tag FROM visible WHERE tag=?)"
		args = append(args, after)
	}
	return s.tagPage(ctx, query+" ORDER BY books DESC,tag", args, limit)
}

func (s *Tags) ShelfTags(ctx context.Context, libraries []string, series, search, after string, limit int) (TagPage, error) {
	scope, libraryArgs := tagScope(libraries, series)
	// Search each distinct name once, even when thousands of volumes share it.
	query := "SELECT names.tag, (SELECT count(*) FROM book_tags member CROSS JOIN shelf ON id=member.book_id WHERE member.tag=names.tag AND " + scope + ") AS books FROM (SELECT DISTINCT tag FROM book_tags WHERE tag>? ORDER BY tag LIMIT -1) names WHERE "
	search = strings.TrimSpace(search)
	args := append(libraryArgs, after)
	if search != "" {
		// Case conversion cannot change a match consisting only of Han or kana.
		if strings.IndexFunc(search, func(r rune) bool {
			return !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana)
		}) == -1 {
			query += "instr(tag,?)>0 AND "
		} else {
			// One byte per character means the UTF-8 tag is ASCII.
			query += "(instr(CASE WHEN length(CAST(tag AS BLOB))=length(tag) THEN lower(tag) ELSE unicode_lower(tag) END,?)>0 OR EXISTS (SELECT 1 FROM tag_aliases a WHERE a.tag=names.tag AND instr(a.alias,?)>0)) AND "
			args = append(args, strings.ToLower(search))
			search = aliasKey(search)
		}
		args = append(args, strings.ToLower(search))
	}
	return s.tagPage(ctx, query+"books>0 ORDER BY tag", args, limit)
}

func (s *Tags) tagPage(ctx context.Context, query string, args []any, limit int) (TagPage, error) {
	page := TagPage{Items: []string{}, Counts: make(map[string]int), Aliases: make(map[string]string)}
	if limit < 1 || limit > 100 {
		return page, errors.New("invalid tag limit")
	}
	rows, err := s.db.QueryContext(ctx, "SELECT tags.tag,tags.books,"+tagAliases+" FROM ("+query+" LIMIT ?) tags", append(args, limit+1)...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Items) == limit {
			page.HasMore = true
			break
		}
		var tag, aliases string
		var count int
		if err := rows.Scan(&tag, &count, &aliases); err != nil {
			return page, err
		}
		page.Counts[tag] = count
		if aliases != "" {
			page.Aliases[tag] = aliases
		}
		page.Items = append(page.Items, tag)
	}
	return page, rows.Err()
}

func (lib *Library) BookCards(ids []string, canRead func(string) bool) []ShelfItem {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	cards := make([]ShelfItem, 0, len(ids))
	for _, id := range ids {
		book, ok := lib.lookup(id)
		if ok && canRead(book.LibraryID) {
			cards = append(cards, ShelfItem{ID: id, Source: book.Source, LibraryID: book.LibraryID, Title: book.Title, Series: book.Series, Pages: book.Pages, Modified: book.Modified})
		}
	}
	return cards
}

func IsReadTimeSort(sort string) bool {
	return sort == "read-desc" || sort == "read-asc"
}

func (s *Tags) ShelfReleaseYears(ctx context.Context, libraries []string, series string) ([]string, error) {
	scope, args := libraryFilter(libraries)
	if series != "" {
		scope += " AND series=?"
		args = append(args, series)
	}
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT substr(release_date,1,4) AS year FROM shelf WHERE "+scope+" AND release_date<>'' ORDER BY year DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	years := []string{}
	for rows.Next() {
		var year string
		if err := rows.Scan(&year); err != nil {
			return nil, err
		}
		years = append(years, year)
	}
	return years, rows.Err()
}
