package catalog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"
)

func (s *Tags) PopularTags(ctx context.Context, libraries []string, series, search, after string, limit int) (TagPage, error) {
	return s.tagPage(ctx, libraries, series, strings.TrimSpace(search), after, limit, true)
}

func (s *Tags) ShelfTags(ctx context.Context, libraries []string, series, search, after string, limit int) (TagPage, error) {
	return s.tagPage(ctx, libraries, series, strings.TrimSpace(search), after, limit, false)
}

func matchingAliases(ctx context.Context, tx *sql.Tx, term string) (map[string]bool, error) {
	if strings.IndexFunc(term, func(r rune) bool { return !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) }) < 0 {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, "SELECT tag FROM tag_aliases WHERE instr(alias,?)>0", aliasKey(term))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matches := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		matches[name] = true
	}
	return matches, rows.Err()
}

func (s *Tags) tagPage(ctx context.Context, libraries []string, series, search, after string, limit int, popular bool) (TagPage, error) {
	page := TagPage{Items: []string{}, Counts: make(map[string]int), Aliases: make(map[string]string)}
	if limit < 1 || limit > 100 {
		return page, errors.New("invalid tag limit")
	}
	tx, err := s.queryDB().BeginTx(ctx, nil)
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	idx, err := s.filterIndex(ctx, tx)
	if err != nil {
		return page, err
	}
	ranges := idx.scope(libraries, series)
	if len(ranges) == 0 {
		return page, nil
	}
	aliases, err := matchingAliases(ctx, tx, search)
	if err != nil {
		return page, err
	}
	term := strings.ToLower(search)
	matches := func(name string) bool {
		return term == "" || aliases[name] || strings.Contains(strings.ToLower(name), term)
	}
	type option struct {
		name  string
		count int
	}
	compare := func(a, b option) int {
		if popular && a.count != b.count {
			return cmp.Compare(b.count, a.count)
		}
		return strings.Compare(a.name, b.name)
	}
	count := func(list []int) int {
		n := 0
		for _, r := range ranges {
			n += len(r.members(list))
		}
		return n
	}
	cursor := option{name: after}
	if popular && after != "" {
		cursor.count = count(idx.postings[after])
		if cursor.count == 0 || !matches(after) {
			return page, nil
		}
	}
	// Retain only the best page and one lookahead, even for broad searches.
	best := make([]option, 0, limit+2)
	for name, slots := range idx.postings {
		if !matches(name) {
			continue
		}
		item := option{name, count(slots)}
		if item.count == 0 || after != "" && compare(item, cursor) <= 0 {
			continue
		}
		if len(best) > limit && compare(item, best[limit]) >= 0 {
			continue
		}
		at, _ := slices.BinarySearchFunc(best, item, compare)
		best = slices.Insert(best, at, item)
		best = best[:min(limit+1, len(best))]
	}
	page.HasMore = len(best) > limit
	for _, item := range best[:min(limit, len(best))] {
		page.Items = append(page.Items, item.name)
		page.Counts[item.name] = item.count
	}
	if len(page.Items) == 0 {
		return page, ctx.Err()
	}
	data, _ := json.Marshal(page.Items)
	rows, err := tx.QueryContext(ctx, "SELECT tags.tag,"+tagAliases+" FROM (SELECT value AS tag FROM json_each(?)) tags", string(data))
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, alias string
		if err := rows.Scan(&name, &alias); err != nil {
			return page, err
		}
		if alias != "" {
			page.Aliases[name] = alias
		}
	}
	return page, rows.Err()
}
