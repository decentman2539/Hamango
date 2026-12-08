package catalog

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

type ReadList struct {
	ID       int64    `json:"id"`
	Revision int64    `json:"revision"`
	Name     string   `json:"name"`
	Books    []string `json:"books"`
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
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS ` + table + ` (
 id INTEGER PRIMARY KEY, revision INTEGER NOT NULL,
 name TEXT NOT NULL, books TEXT NOT NULL)`)
	return &ReadLists{db, table}, err
}

func (l *ReadLists) All() ([]ReadList, error) {
	rows, err := l.db.Query("SELECT id, revision, name, books FROM " + l.table + " ORDER BY name,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lists := []ReadList{}
	for rows.Next() {
		var list ReadList
		var books []byte
		if err := rows.Scan(&list.ID, &list.Revision, &list.Name, &books); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(books, &list.Books); err != nil {
			return nil, err
		}
		lists = append(lists, list)
	}
	return lists, rows.Err()
}

func (l *ReadLists) Save(list *ReadList) error {
	list.Name = strings.TrimSpace(list.Name)
	if list.Name == "" {
		return ErrInvalidList
	}
	seen := map[string]bool{}
	for _, id := range list.Books {
		if id == "" || seen[id] {
			return ErrInvalidList
		}
		seen[id] = true
	}
	if list.Books == nil {
		list.Books = []string{}
	}
	books, err := json.Marshal(list.Books)
	if err != nil {
		return err
	}
	if list.ID == 0 {
		result, err := l.db.Exec("INSERT INTO "+l.table+"(revision,name,books) VALUES(1,?,?)", list.Name, string(books))
		if err != nil {
			return err
		}
		list.ID, err = result.LastInsertId()
		list.Revision = 1
		return err
	}
	result, err := l.db.Exec("UPDATE "+l.table+" SET revision=revision+1,name=?,books=? WHERE id=? AND revision=?", list.Name, string(books), list.ID, list.Revision)
	if err != nil {
		return err
	}
	changes, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changes == 0 {
		return ErrStaleList
	}
	list.Revision++
	return nil
}

type ListNavigation struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Next string `json:"next"`
}

func (l *ReadLists) Navigation(listID int64, bookID string, libraries []int64) (ListNavigation, error) {
	scope, args := libraryFilter(libraries)
	query := `SELECT list_id,name,next_id FROM (
 SELECT list.id AS list_id,list.name,book.id AS book_id,
 lead(book.id,1,'') OVER (ORDER BY member.key) AS next_id
 FROM readlists AS list
 JOIN json_each(list.books) AS member
 JOIN shelf AS book ON book.id=member.value
 WHERE list.id=? AND ` + scope + `
 ) WHERE book_id=?`
	params := append([]any{listID}, args...)
	var navigation ListNavigation
	err := l.db.QueryRow(query, append(params, bookID)...).Scan(&navigation.ID, &navigation.Name, &navigation.Next)
	return navigation, err
}
