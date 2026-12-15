package catalog

import (
	"encoding/json"
	"slices"
	"time"
)

type ListSummary struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Revision int64  `json:"revision"`
	Count    int    `json:"count"`
}

func listMemberRows(admin bool, libraries []string) (string, []any) {
	const members = " FROM readlists list CROSS JOIN json_each(list.books) member"
	if admin {
		return members, nil
	}
	where, args := libraryFilter(libraries)
	// Visit only books named in this list, then check library access.
	return members + " CROSS JOIN shelf ON shelf.id=member.value AND " + where, args
}

func (l *ReadLists) Summaries(id int64, admin bool, libraries []string) ([]ListSummary, error) {
	return l.summaries(id, admin, libraries, "")
}

func (l *ReadLists) ScopedSummaries(id int64, libraries []string, series string) ([]ListSummary, error) {
	return l.summaries(id, false, libraries, series)
}

func (l *ReadLists) summaries(id int64, admin bool, libraries []string, series string) ([]ListSummary, error) {
	var args []any
	query := "SELECT list.id,list.name,list.revision,json_array_length(list.books) FROM readlists list"
	if !admin {
		var scope string
		scope, args = listMemberRows(false, libraries)
		query = "SELECT list.id,list.name,list.revision,count(*)" + scope
		if series != "" {
			query += " AND shelf.series=?"
			args = append(args, series)
		}
	}
	if id != 0 {
		query += " WHERE list.id=?"
		args = append(args, id)
	}
	if !admin {
		query += " GROUP BY list.id"
	}
	rows, err := l.db.Query(query+" ORDER BY list.name,list.id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ListSummary{}
	for rows.Next() {
		var list ListSummary
		if err := rows.Scan(&list.ID, &list.Name, &list.Revision, &list.Count); err != nil {
			return nil, err
		}
		result = append(result, list)
	}
	return result, rows.Err()
}
func (l *ReadLists) MemberIDs(id int64, offset int, admin bool, libraries []string) ([]string, error) {
	scope, args := listMemberRows(admin, libraries)
	query := "SELECT member.value" + scope + " WHERE list.id=? ORDER BY member.key LIMIT 24 OFFSET ?"
	rows, err := l.db.Query(query, append(args, id, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
func (l *ReadLists) editableList(id, revision int64) (ReadList, error) {
	var list ReadList
	var raw []byte
	err := l.db.QueryRow("SELECT id,name,revision,books FROM readlists WHERE id=?", id).Scan(&list.ID, &list.Name, &list.Revision, &raw)
	if err != nil {
		return list, err
	}
	if list.Revision != revision {
		return list, ErrStaleList
	}
	if err := json.Unmarshal(raw, &list.Books); err != nil {
		return list, err
	}
	return list, nil
}

// appendOne avoids decoding the whole list into Go strings for a single selection.
func (l *ReadLists) appendOne(id, revision int64, book string) (int, error) {
	tx, err := l.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE readlists SET books=json_insert(books,'$[#]',?), revision=revision+1, modified_at=?
 WHERE id=? AND revision=? AND ?<>'' AND NOT EXISTS (SELECT 1 FROM json_each(books) WHERE value=?)`, book, time.Now().UnixNano(), id, revision, book, book)
	if err != nil {
		return 0, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if rows == 0 {
		var storedRevision int64
		if err := tx.QueryRow("SELECT revision FROM readlists WHERE id=?", id).Scan(&storedRevision); err != nil {
			return 0, err
		}
		if storedRevision != revision {
			return 0, ErrStaleList
		}
		if book == "" {
			return 0, ErrInvalidList
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(rows), nil
}

func (l *ReadLists) AppendBooks(id, revision int64, books []string) (int, error) {
	if len(books) == 1 {
		return l.appendOne(id, revision, books[0])
	}
	list, err := l.editableList(id, revision)
	if err != nil {
		return 0, err
	}
	seen := make(map[string]bool, len(list.Books))
	for _, book := range list.Books {
		seen[book] = true
	}
	original := len(list.Books)
	for _, book := range books {
		if book == "" {
			return 0, ErrInvalidList
		}
		if !seen[book] {
			list.Books = append(list.Books, book)
			seen[book] = true
		}
	}
	added := len(list.Books) - original
	if added == 0 {
		return 0, nil
	}
	if err := l.saveValidated(l.db, &list); err != nil {
		return 0, err
	}
	return added, nil
}

func (l *ReadLists) ChangeMember(id, revision int64, book, action string) error {
	list, err := l.editableList(id, revision)
	if err != nil {
		return err
	}
	index := slices.Index(list.Books, book)
	switch action {
	case "add":
		if book == "" || index >= 0 {
			return ErrInvalidList
		}
		list.Books = append(list.Books, book)
	case "remove":
		if index < 0 {
			return ErrInvalidList
		}
		list.Books = slices.Delete(list.Books, index, index+1)
	case "up", "down":
		target := index - 1
		if action == "down" {
			target = index + 1
		}
		if index < 0 || target < 0 || target >= len(list.Books) {
			return ErrInvalidList
		}
		list.Books[index], list.Books[target] = list.Books[target], list.Books[index]
	default:
		return ErrInvalidList
	}
	return l.saveValidated(l.db, &list)
}
