package catalog

import "strings"

type NamedList struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (s *Collections) SearchNames(term string, libraries []int64, admin bool, offset int) ([]NamedList, error) {
	return s.rows.SearchNames(term, libraries, admin, offset)
}

// SearchNames returns one extra match so the caller can offer another page.
func (s *ReadLists) SearchNames(term string, libraries []int64, admin bool, offset int) ([]NamedList, error) {
	query := "SELECT list.id,list.name FROM " + s.table + " list WHERE instr(unicode_lower(list.name),?)>0"
	args := []any{strings.ToLower(term)}
	if !admin {
		scope, ids := libraryFilter(libraries)
		member := "shelf.id=member.value"
		if s.table == "collections" {
			member = "shelf.library_id=json_extract(member.value,'$.libraryId') AND shelf.series=json_extract(member.value,'$.series')"
		}
		query += " AND EXISTS(SELECT 1 FROM json_each(list.books) member JOIN shelf ON " + member + " WHERE " + scope + ")"
		args = append(args, ids...)
	}
	rows, err := s.db.Query(query+" ORDER BY list.name,list.id LIMIT 25 OFFSET ?", append(args, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matches := []NamedList{}
	for rows.Next() {
		var match NamedList
		if err := rows.Scan(&match.ID, &match.Name); err != nil {
			return nil, err
		}
		matches = append(matches, match)
	}
	return matches, rows.Err()
}
