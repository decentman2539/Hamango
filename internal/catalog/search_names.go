package catalog

import (
	"context"
	"strings"
)

type NamedList struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (s *Collections) SearchNames(ctx context.Context, term string, libraries []string, admin bool, offset int) ([]NamedList, error) {
	return s.rows.SearchNames(ctx, term, libraries, admin, offset)
}

// SearchNames returns one extra match so the caller can offer another page.
func (s *ReadLists) SearchNames(ctx context.Context, term string, libraries []string, admin bool, offset int) ([]NamedList, error) {
	return s.namedMatches(ctx, term, libraries, admin, "", 25, offset)
}

func (s *Collections) ScopedSummaries(ctx context.Context, libraries []string, series string) ([]NamedList, error) {
	return s.rows.namedMatches(ctx, "", libraries, false, series, -1, 0)
}

func (s *ReadLists) namedMatches(ctx context.Context, term string, libraries []string, admin bool, series string, limit, offset int) ([]NamedList, error) {
	source := s.table
	var args []any
	if source == "readlists" {
		source = visibleLists
		args = append(args, s.viewer)
	}
	query := "SELECT list.id,list.name FROM " + source + " list WHERE instr(unicode_lower(list.name),?)>0"
	args = append(args, strings.ToLower(term))
	if !admin || s.table == "readlists" {
		scope, ids := libraryFilter(libraries)
		member := "shelf.id=member.value"
		if s.table == "collections" {
			member = "shelf.library_id=json_extract(member.value,'$.libraryId') AND shelf.series=json_extract(member.value,'$.series')"
		}
		query += " AND ("
		if admin {
			query += "list.owner_id=? OR "
			args = append(args, s.viewer)
		}
		query += "EXISTS(SELECT 1 FROM json_each(list.books) member JOIN shelf ON " + member + " WHERE " + scope
		args = append(args, ids...)
		if series != "" {
			query += " AND shelf.series=?"
			args = append(args, series)
		}
		query += "))"
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY list.name,list.id LIMIT ? OFFSET ?", append(args, limit, offset)...)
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
