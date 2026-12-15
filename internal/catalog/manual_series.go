package catalog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
)

func manualID(id int64) string { return "m" + strconv.FormatInt(id, 10) }

func (c *Collections) publishManual(tags *Tags) {
	groups := make([]ManualSeries, len(c.manual))
	for i, row := range c.manual {
		groups[i] = ManualSeries{ID: manualID(row.ID), Books: row.Books}
	}
	tags.SetManualSeries(groups)
}

func (c *Collections) BindManualSeries(tags *Tags) {
	c.manualMu.Lock()
	defer c.manualMu.Unlock()
	c.publishManual(tags)
}

// Only committed changes are published. Readers keep an immutable snapshot
// while another administrator changes the collection.
func (c *Collections) ChangeManualSeries(tags *Tags, row ReadList, remove bool) (string, error) {
	c.manualMu.Lock()
	defer c.manualMu.Unlock()
	if remove {
		if err := c.works.Delete(row.ID, row.Revision); err != nil {
			return "", err
		}
	} else {
		if len(row.Books) == 0 {
			return "", ErrInvalidList
		}
		row.Books = slices.Clone(row.Books)
		if err := c.saveManual(&row); err != nil {
			return "", err
		}
	}
	next := make([]ReadList, 0, len(c.manual)+1)
	for _, prev := range c.manual {
		if prev.ID != row.ID {
			next = append(next, prev)
		}
	}
	if !remove {
		at, _ := slices.BinarySearchFunc(next, row, func(a, b ReadList) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
		next = slices.Insert(next, at, row)
	}
	c.manual = next
	c.publishManual(tags)
	return manualID(row.ID), nil
}

// Check new members against the same database snapshot as the revisioned
// write. Existing members may be temporarily offline during a scan.
func (c *Collections) saveManual(row *ReadList) error {
	books, err := json.Marshal(row.Books)
	if err != nil {
		return err
	}
	tx, err := c.works.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var invalid bool
	err = tx.QueryRow(`SELECT EXISTS (
 SELECT 1 FROM json_each(?) member
 WHERE NOT EXISTS (SELECT 1 FROM shelf WHERE id=member.value)
 AND member.value NOT IN (SELECT value FROM manual_series, json_each(books) WHERE manual_series.id=?)
 )`, string(books), row.ID).Scan(&invalid)
	if err != nil {
		return err
	}
	if invalid {
		return ErrInvalidList
	}
	if err = c.works.save(tx, row); err != nil {
		return err
	}
	return tx.Commit()
}

func (c *Collections) RemoveManualOffline(tx *sql.Tx, ids string) error {
	return c.works.RemoveOfflineMembers(tx, ids)
}

func (c *Collections) RemoveManualLibrary(tx *sql.Tx, library string) error {
	return c.works.RemoveLibraryMembers(tx, library)
}

func (c *Collections) RefreshManualSeries(tags *Tags) error {
	c.manualMu.Lock()
	defer c.manualMu.Unlock()
	rows, err := c.works.All()
	if err != nil {
		return err
	}
	c.manual = rows
	c.publishManual(tags)
	return nil
}

type SeriesSummary struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Count    int       `json:"count"`
	Editions int       `json:"editions,omitempty"`
	Cover    ShelfItem `json:"cover"`
}

func (c *Collections) manualSnapshot() []ReadList {
	c.manualMu.Lock()
	defer c.manualMu.Unlock()
	return c.manual
}

func (lib *Library) visibleManual(books []string, canRead func(string) bool, offset, limit int) (int, []string) {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	var ids []string
	count := 0
	for _, id := range books {
		if i, ok := lib.byID[id]; ok && canRead(lib.books[i].LibraryID) {
			if count >= offset && len(ids) < limit {
				ids = append(ids, id)
			}
			count++
		}
	}
	return count, ids
}

// Count only visible books, and only materialize a cover for the requested page.
func (c *Collections) ManualPage(ctx context.Context, s *Tags, lib *Library, canRead func(string) bool, admin bool, query CollectionFilter, offset, limit int) ([]SeriesSummary, int, error) {
	if query.hasTags() {
		if err := s.WarmRecommendations(ctx, lib); err != nil {
			return nil, 0, err
		}
	}
	rows := c.manualSnapshot()
	items := []SeriesSummary{}
	total := 0
	idx := &s.recommendations
	for _, row := range rows {
		if !query.matchesName(row.Name) {
			continue
		}
		if query.hasTags() {
			idx.mu.RLock()
			matches := query.matchesTags(idx.memberTags(row.Books, canRead, query))
			idx.mu.RUnlock()
			if !matches {
				continue
			}
		}
		wantCover := 0
		if total >= offset && len(items) < limit {
			wantCover = 1
		}
		count, cover := lib.visibleManual(row.Books, canRead, 0, wantCover)
		if count == 0 && !admin {
			continue
		}
		total++
		if total <= offset || len(items) >= limit {
			continue
		}
		item := SeriesSummary{ID: manualID(row.ID), Name: row.Name, Count: count}
		if cards := lib.BookCards(cover, canRead); len(cards) > 0 {
			item.Cover = cards[0]
		}
		items = append(items, item)
	}
	return items, total, nil
}

func (c *Collections) ManualMembers(lib *Library, id string, canRead func(string) bool, admin bool, offset, limit int) (ReadList, []string, int, bool) {
	for _, row := range c.manualSnapshot() {
		if manualID(row.ID) != id {
			continue
		}
		total, ids := lib.visibleManual(row.Books, canRead, offset, limit)
		if !admin {
			row.Revision = 0
		}
		return row, ids, total, admin || total > 0
	}
	return ReadList{}, nil, 0, false
}
