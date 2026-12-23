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
	Owned    bool   `json:"owned"`
	Public   bool   `json:"public"`
	Cover    string `json:"cover,omitempty"`
}

func (l *ReadLists) listMemberRows(libraries []string) (string, []any) {
	const members = " FROM " + visibleLists + " list CROSS JOIN json_each(list.books) member"
	where, args := libraryFilter(libraries)
	// Visit only books named in this list, then check library access.
	return members + " CROSS JOIN shelf ON shelf.id=member.value AND " + where, append([]any{l.viewer}, args...)
}

func (l *ReadLists) Summaries(id int64, admin bool, libraries []string) ([]ListSummary, error) {
	return l.summaries(id, admin, libraries, "", true)
}

func (l *ReadLists) ScopedSummaries(id int64, libraries []string, series string) ([]ListSummary, error) {
	return l.summaries(id, false, libraries, series, false)
}

func (l *ReadLists) summaries(id int64, admin bool, libraries []string, series string, includeOwn bool) ([]ListSummary, error) {
	args := []any{l.viewer, l.viewer}
	query := "SELECT list.id,list.name,list.revision,list.owner_id=?,list.public,"
	// Only administrators managing their own lists need offline slots.
	if admin {
		query += "CASE WHEN list.owner_id=? THEN json_array_length(list.books) ELSE count(shelf.id) END,"
		args = append(args, l.viewer)
	} else {
		query += "count(shelf.id),"
	}
	scope, ids := libraryFilter(libraries)
	query += `coalesce(json_extract(list.books,'$['||min(member.key) FILTER (WHERE shelf.id IS NOT NULL)||']'),'')
 FROM ` + visibleLists + ` list LEFT JOIN json_each(list.books) member LEFT JOIN shelf ON shelf.id=member.value AND ` + scope
	args = append(args, ids...)
	if series != "" {
		query += " AND shelf.series=?"
		args = append(args, series)
	}
	if id != 0 {
		query += " WHERE list.id=?"
		args = append(args, id)
	}
	query += " GROUP BY list.id HAVING count(shelf.id)>0"
	if includeOwn && (admin || l.viewer > 0) {
		query += " OR list.owner_id=?"
		args = append(args, l.viewer)
	}
	rows, err := l.db.Query(query+" ORDER BY list.name,list.id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ListSummary{}
	for rows.Next() {
		var list ListSummary
		if err := rows.Scan(&list.ID, &list.Name, &list.Revision, &list.Owned, &list.Public, &list.Count, &list.Cover); err != nil {
			return nil, err
		}
		result = append(result, list)
	}
	return result, rows.Err()
}
func (l *ReadLists) MemberIDs(id int64, offset int, admin bool, libraries []string) ([]string, error) {
	var scope string
	var args []any
	if admin {
		scope = " FROM " + visibleLists + " list CROSS JOIN json_each(list.books) member LEFT JOIN shelf ON shelf.id=member.value"
		scope += " WHERE (list.owner_id=? OR shelf.id IS NOT NULL) AND list.id=?"
		args = []any{l.viewer, l.viewer}
	} else {
		scope, args = l.listMemberRows(libraries)
		scope += " WHERE list.id=?"
	}
	query := "SELECT member.value" + scope + " ORDER BY member.key LIMIT 24 OFFSET ?"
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
	err := l.db.QueryRow("SELECT id,name,revision,books FROM readlists WHERE id=? AND owner_id=?", id, l.viewer).Scan(&list.ID, &list.Name, &list.Revision, &raw)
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
	result, err := l.update(tx, `UPDATE readlists SET books=json_insert(books,'$[#]',?), revision=revision+1, modified_at=?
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
		if err := tx.QueryRow("SELECT revision FROM readlists WHERE id=? AND owner_id=?", id, l.viewer).Scan(&storedRevision); err != nil {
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

func (l *ReadLists) ChangeMember(id, revision int64, book, action string, visible func(string) bool) error {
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
		if index < 0 {
			return ErrInvalidList
		}
		step := -1
		if action == "down" {
			step = 1
		}
		// Leave inaccessible books in their original slots.
		target := index + step
		for target >= 0 && target < len(list.Books) && visible != nil && !visible(list.Books[target]) {
			target += step
		}
		if target < 0 || target >= len(list.Books) {
			return ErrInvalidList
		}
		list.Books[index], list.Books[target] = list.Books[target], list.Books[index]
	default:
		return ErrInvalidList
	}
	return l.saveValidated(l.db, &list)
}
