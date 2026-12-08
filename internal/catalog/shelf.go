package catalog

import (
	"database/sql"
	"errors"
	"strings"
	"unicode"
)

// Bare volume numbers and 第N卷 titles share the numeric series order.
const titleDigits = `CASE WHEN title GLOB '第*卷' THEN substr(title,2,length(title)-2) ELSE title END`
const volumeDigits = `CASE WHEN (` + titleDigits + `) <> '' AND (` + titleDigits + `) NOT GLOB '*[^0-9]*'
 THEN ltrim((` + titleDigits + `),'0') END`
const volumeOrder = `(` + volumeDigits + `) IS NULL,length(` + volumeDigits + `),(` + volumeDigits + `),title,id`

const shelfSchema = `CREATE TABLE IF NOT EXISTS shelf (
 id TEXT PRIMARY KEY, library_id INTEGER NOT NULL, series TEXT NOT NULL,
 title TEXT NOT NULL, search TEXT NOT NULL, pages INTEGER NOT NULL, modified TEXT NOT NULL
 ) WITHOUT ROWID;
 CREATE INDEX IF NOT EXISTS shelf_by_library ON shelf(library_id,series,title,id);
 CREATE INDEX IF NOT EXISTS shelf_by_title ON shelf(library_id,title,id);
 DROP INDEX IF EXISTS shelf_by_volume;
 CREATE INDEX IF NOT EXISTS shelf_by_volume_number ON shelf(library_id,series,` + volumeOrder + `);`

func searchText(b Book) string {
	return strings.ToLower(strings.TrimSpace(b.Title + " " + b.Series + " " + b.Writer))
}

func indexBook(tx *sql.Tx, b Book) error {
	_, err := tx.Exec("INSERT OR REPLACE INTO shelf(id,library_id,series,title,search,pages,modified) VALUES(?,?,?,?,?,?,?)", b.ID, b.LibraryID, b.Series, b.Title, searchText(b), b.Pages, b.Modified)
	return err
}

var ErrReadState = errors.New("无效阅读状态")

var ErrShelfSort = errors.New("无效书架排序")

type ShelfFilter struct {
	Sort           string
	UserID         int64
	States         []string
	ExcludeList    int64
	Libraries      []int64
	Tags           []string
	ExcludedTags   []string
	Search, Series string
	Limit, Offset  int
}
type ShelfItem struct {
	Source    string `json:"source,omitempty"`
	ID        string `json:"id"`
	LibraryID int64  `json:"libraryId"`
	Title     string `json:"title"`
	Series    string `json:"series"`
	Pages     int    `json:"pages"`
	Modified  string `json:"modified"`
}
type ShelfPage struct {
	Items []ShelfItem `json:"items"`
	Total int         `json:"total"`
}

func libraryFilter(libraries []int64) (string, []any) {
	if len(libraries) == 0 {
		return "0", nil
	}
	args := make([]any, len(libraries))
	for i, id := range libraries {
		args[i] = id
	}
	return "library_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(args)), ",") + ")", args
}
func (s *Tags) Shelf(q ShelfFilter) (ShelfPage, error) {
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
	default:
		return result, ErrShelfSort
	}
	scope, args := libraryFilter(q.Libraries)
	from := " FROM shelf"
	where := " WHERE " + scope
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
				return result, ErrReadState
			}
		}
		from += " LEFT JOIN progress p ON p.book_id=shelf.id AND p.user_id=?"
		where += " AND (" + strings.Join(conditions, " OR ") + ")"
		args = append([]any{q.UserID}, args...)
	}
	if q.ExcludeList > 0 {
		where += " AND id NOT IN (SELECT member.value FROM readlists l JOIN json_each(l.books) member WHERE l.id=?)"
		args = append(args, q.ExcludeList)
	}
	if q.Series != "" {
		where += " AND series=?"
		args = append(args, q.Series)
	}
	if q.Search != "" {
		where += " AND instr(search,?)>0"
		args = append(args, strings.ToLower(q.Search))
	}
	tx, err := s.db.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	spansPage := func(tag string) (bool, error) {
		var more bool
		err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM book_tags WHERE tag=? LIMIT 1 OFFSET ?)", tag, q.Limit).Scan(&more)
		return more, err
	}
	tags := cleanTags(q.Tags)
	if len(tags) > 1 {
		// Start with the smallest posting list. Each remaining membership check
		// uses the (book_id,tag) primary key.
		seed := 0
		smallest := int64(-1)
		for i, tag := range tags {
			var count int64
			if err := tx.QueryRow("SELECT COUNT(*) FROM book_tags WHERE tag=?", tag).Scan(&count); err != nil {
				return result, err
			}
			if count == 0 {
				return result, nil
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
			return result, err
		}
		if more {
			where += " AND id IN (SELECT book_id FROM book_tags WHERE tag=?)"
		} else {
			from = " FROM book_tags seed CROSS JOIN" + strings.TrimPrefix(from, " FROM")
			where += " AND seed.tag=? AND shelf.id=seed.book_id"
		}
		args = append(args, tags[0])
	}
	for _, tag := range cleanTags(q.ExcludedTags) {
		more, err := spansPage(tag)
		if err != nil {
			return result, err
		}
		if more {
			where += " AND NOT EXISTS (SELECT 1 FROM book_tags excluded WHERE excluded.book_id=shelf.id AND excluded.tag=?)"
		} else {
			where += " AND shelf.id NOT IN (SELECT book_id FROM book_tags WHERE tag=?)"
		}
		args = append(args, tag)
	}
	where = from + where
	if err := tx.QueryRow("SELECT COUNT(*)"+where, args...).Scan(&result.Total); err != nil {
		return result, err
	}
	if q.Offset >= result.Total {
		return result, nil
	}
	rows, err := tx.Query("SELECT id,library_id,title,series,pages,modified"+where+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(args, q.Limit, q.Offset)...)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var b ShelfItem
		if err := rows.Scan(&b.ID, &b.LibraryID, &b.Title, &b.Series, &b.Pages, &b.Modified); err != nil {
			return result, err
		}
		result.Items = append(result.Items, b)
	}
	return result, rows.Err()
}

type TagPage struct {
	Items   []string `json:"items"`
	HasMore bool     `json:"hasMore"`
}

func (s *Tags) ShelfTags(libraries []int64, search, after string, limit int) (TagPage, error) {
	page := TagPage{Items: []string{}}
	if limit < 1 || limit > 100 {
		return page, errors.New("invalid tag limit")
	}
	scope, libraryArgs := libraryFilter(libraries)
	// Search each distinct name once, even when thousands of volumes share it.
	query := "SELECT tag FROM (SELECT DISTINCT tag FROM book_tags WHERE tag>? ORDER BY tag LIMIT -1) names WHERE "
	args := []any{after}
	if search != "" {
		// Case conversion cannot change a match consisting only of Han or kana.
		if strings.IndexFunc(search, func(r rune) bool {
			return !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana)
		}) == -1 {
			query += "instr(tag,?)>0 AND "
		} else {
			// One byte per character means the UTF-8 tag is ASCII.
			query += "instr(CASE WHEN length(CAST(tag AS BLOB))=length(tag) THEN lower(tag) ELSE unicode_lower(tag) END,?)>0 AND "
		}
		args = append(args, strings.ToLower(search))
	}
	query += "EXISTS (SELECT 1 FROM book_tags member CROSS JOIN shelf ON id=member.book_id WHERE member.tag=names.tag AND " + scope + ")"
	args = append(args, libraryArgs...)
	rows, err := s.db.Query(query+" ORDER BY tag LIMIT ?", append(args, limit+1)...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Items) == limit {
			page.HasMore = true
			break
		}
		var tag string
		if err := rows.Scan(&tag); err != nil {
			return page, err
		}
		page.Items = append(page.Items, tag)
	}
	return page, rows.Err()
}

func (lib *Library) BookCards(ids []string, canRead func(int64) bool) []ShelfItem {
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
