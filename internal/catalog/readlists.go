package catalog

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type ReadList struct {
	CreatedAt  int64    `json:"-"`
	ModifiedAt int64    `json:"-"`
	ID         int64    `json:"id"`
	Revision   int64    `json:"revision"`
	Name       string   `json:"name"`
	Books      []string `json:"books"`
}

type ReadLists struct {
	db    *sql.DB
	table string
}

var ErrStaleList = errors.New("列表已变更，请重新加载")
var ErrInvalidList = errors.New("请填写列表名称，并确保成员不重复")

func NewReadLists(db *sql.DB) (*ReadLists, error) {
	return newListStore(db, "readlists")
}

// table is an internal schema constant. The books column retains the original schema.
func newListStore(db *sql.DB, table string) (*ReadLists, error) {
	schema := "(id INTEGER PRIMARY KEY AUTOINCREMENT, revision INTEGER NOT NULL, name TEXT NOT NULL, books TEXT NOT NULL)"
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("CREATE TABLE IF NOT EXISTS " + table + schema); err != nil {
		return nil, err
	}
	var definition string
	if err := tx.QueryRow("SELECT sql FROM sqlite_schema WHERE type='table' AND name=?", table).Scan(&definition); err != nil {
		return nil, err
	}
	if !strings.Contains(strings.ToUpper(definition), "AUTOINCREMENT") {
		// Preserve existing identities while preventing a stale URL from targeting a new list.
		if _, err := tx.Exec("ALTER TABLE " + table + " RENAME TO " + table + "_legacy"); err != nil {
			return nil, err
		}
		if _, err := tx.Exec("CREATE TABLE " + table + schema); err != nil {
			return nil, err
		}
		if _, err := tx.Exec("INSERT INTO " + table + " SELECT id,revision,name,books FROM " + table + "_legacy"); err != nil {
			return nil, err
		}
		if _, err := tx.Exec("DROP TABLE " + table + "_legacy"); err != nil {
			return nil, err
		}
	}
	for _, column := range []string{"created_at", "modified_at"} {
		if !strings.Contains(definition, column) {
			if _, err := tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " INTEGER NOT NULL DEFAULT 0"); err != nil {
				return nil, err
			}
		}
	}

	if _, err := tx.Exec("CREATE INDEX IF NOT EXISTS " + table + "_name ON " + table + "(name)"); err != nil {
		return nil, err
	}
	return &ReadLists{db, table}, tx.Commit()
}

func (l *ReadLists) All() ([]ReadList, error) {
	return l.matching(0)
}

func (l *ReadLists) Find(id int64) (ReadList, bool, error) {
	if id <= 0 {
		return ReadList{}, false, nil
	}
	lists, err := l.matching(id)
	if err != nil || len(lists) == 0 {
		return ReadList{}, false, err
	}
	return lists[0], true, nil
}

func (l *ReadLists) matching(id int64) ([]ReadList, error) {
	query := "SELECT id, revision, name, books, created_at, modified_at FROM " + l.table
	var args []any
	if id != 0 {
		query += " WHERE id=?"
		args = append(args, id)
	}
	rows, err := l.db.Query(query+" ORDER BY name,id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lists := []ReadList{}
	for rows.Next() {
		var list ReadList
		var books []byte
		if err := rows.Scan(&list.ID, &list.Revision, &list.Name, &books, &list.CreatedAt, &list.ModifiedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(books, &list.Books); err != nil {
			return nil, err
		}
		lists = append(lists, list)
	}
	return lists, rows.Err()
}

type listWriter interface {
	Exec(string, ...any) (sql.Result, error)
}

func (l *ReadLists) Save(list *ReadList) error {
	return l.save(l.db, list)
}

func (l *ReadLists) save(db listWriter, list *ReadList) error {
	list.Name = strings.TrimSpace(list.Name)
	if list.Name == "" {
		return ErrInvalidList
	}
	seen := make(map[string]bool, len(list.Books))
	for _, id := range list.Books {
		if id == "" || seen[id] {
			return ErrInvalidList
		}
		seen[id] = true
	}
	return l.saveValidated(db, list)
}

func (l *ReadLists) saveValidated(db listWriter, list *ReadList) error {
	if list.Books == nil {
		list.Books = []string{}
	}
	books, err := json.Marshal(list.Books)
	if err != nil {
		return err
	}
	now := time.Now().UnixNano()
	if list.ID == 0 {
		result, err := db.Exec("INSERT INTO "+l.table+"(revision,name,books,created_at,modified_at) VALUES(1,?,?,?,?)", list.Name, string(books), now, now)
		if err != nil {
			return err
		}
		list.ID, err = result.LastInsertId()
		list.Revision = 1
		list.CreatedAt, list.ModifiedAt = now, now
		return err
	}
	result, err := db.Exec("UPDATE "+l.table+" SET revision=revision+1,name=?,books=?,modified_at=? WHERE id=? AND revision=?", list.Name, string(books), now, list.ID, list.Revision)
	if err := checkListRevision(result, err); err != nil {
		return err
	}
	list.Revision++
	list.ModifiedAt = now
	return nil
}

type ListNavigation struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Previous string `json:"previous"`
	Next     string `json:"next"`
}

func (l *ReadLists) Navigation(listID int64, bookID string, libraries []string) (ListNavigation, error) {
	members, args := listMemberRows(false, libraries)
	query := `WITH target AS MATERIALIZED (
 SELECT member.key AS position FROM readlists list CROSS JOIN json_each(list.books) member
 WHERE list.id=? AND member.value=?
 )
 SELECT list.id,list.name,
 coalesce(json_extract(list.books,'$[' || max(member.key) FILTER (WHERE member.key < target.position) || ']'),''),
 coalesce(json_extract(list.books,'$[' || min(member.key) FILTER (WHERE member.key > target.position) || ']'),'')` + members + `
 CROSS JOIN target WHERE list.id=?
 GROUP BY list.id HAVING count(*) FILTER (WHERE member.key=target.position)>0`
	var navigation ListNavigation
	params := append([]any{listID, bookID}, args...)
	err := l.db.QueryRow(query, append(params, listID)...).Scan(&navigation.ID, &navigation.Name, &navigation.Previous, &navigation.Next)
	return navigation, err
}

func (l *ReadLists) Rename(id, revision int64, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return ErrInvalidList
	}
	return checkListRevision(l.db.Exec("UPDATE "+l.table+" SET name=?, revision=revision+1, modified_at=? WHERE id=? AND revision=?", name, time.Now().UnixNano(), id, revision))
}
func (l *ReadLists) Delete(id, revision int64) error {
	return checkListRevision(l.db.Exec("DELETE FROM "+l.table+" WHERE id=? AND revision=?", id, revision))
}
func checkListRevision(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	changes, err := result.RowsAffected()
	if err == nil && changes == 0 {
		return ErrStaleList
	}
	return err
}

type ListReading struct {
	BookID string `json:"bookId"`
	Page   int    `json:"page"`
}

func (l *ReadLists) Reading(listID, user int64, libraries []string) (ListReading, error) {
	members, args := listMemberRows(false, libraries)
	query := `SELECT shelf.id, coalesce(p.page,0)` + members + `
 LEFT JOIN progress AS p ON p.book_id=shelf.id AND p.user_id=?
 WHERE list.id=? AND (p.page IS NULL OR p.page<` + lastPageSQL("shelf") + `)
 ORDER BY (p.page IS NOT NULL) DESC,p.read_at DESC,member.key LIMIT 1`
	var reading ListReading
	params := append(args, user, listID)
	err := l.db.QueryRow(query, params...).Scan(&reading.BookID, &reading.Page)
	if errors.Is(err, sql.ErrNoRows) {
		return reading, nil
	}
	return reading, err
}

func (l *ReadLists) RemoveLibraryMembers(tx *sql.Tx, id string) error {
	_, err := tx.Exec(`UPDATE `+l.table+` SET revision=revision+1, modified_at=?, books=(
 SELECT json_group_array(value) FROM (
 SELECT value FROM json_each(books) WHERE value NOT IN (SELECT id FROM volume_identity WHERE library_id=?) ORDER BY key
 )) WHERE EXISTS (SELECT 1 FROM json_each(books) WHERE value IN (SELECT id FROM volume_identity WHERE library_id=?))`, time.Now().UnixNano(), id, id)
	return err
}

func (l *ReadLists) RemoveOfflineMembers(tx *sql.Tx, ids string) error {
	_, err := tx.Exec(`UPDATE `+l.table+` SET revision=revision+1, modified_at=?, books=(
 SELECT json_group_array(value) FROM (
 SELECT value FROM json_each(books) WHERE value NOT IN (SELECT value FROM json_each(?)) ORDER BY key
 )) WHERE EXISTS (SELECT 1 FROM json_each(books) WHERE value IN (SELECT value FROM json_each(?)))`, time.Now().UnixNano(), ids, ids)
	return err
}
