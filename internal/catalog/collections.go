package catalog

import (
	"database/sql"
	"encoding/json"
	"sync"
	"time"
)

type SeriesRef struct {
	LibraryID string `json:"libraryId"`
	Series    string `json:"series"`
}
type Collection struct {
	Tags     []string    `json:"tags,omitempty"`
	ID       int64       `json:"id"`
	Revision int64       `json:"revision"`
	Name     string      `json:"name"`
	Series   []SeriesRef `json:"series"`
}

type Collections struct {
	rows, works *ReadLists
	manualMu    sync.Mutex
	manual      []ReadList // immutable once published, in display order
}

func NewCollections(db *sql.DB) (*Collections, error) {
	rows, err := newListStore(db, "collections")
	if err != nil {
		return nil, err
	}
	works, err := newListStore(db, "manual_series")
	if err != nil {
		return nil, err
	}
	c := &Collections{rows: rows, works: works}
	c.manual, err = works.All()
	return c, err
}
func (s *Collections) Save(c *Collection) error {
	row := ReadList{ID: c.ID, Revision: c.Revision, Name: c.Name}
	for _, series := range c.Series {
		if !ValidLibraryID(series.LibraryID) || series.Series == "" {
			return ErrInvalidList
		}
		key, err := json.Marshal(series)
		if err != nil {
			return err
		}
		row.Books = append(row.Books, string(key))
	}
	if err := s.rows.Save(&row); err != nil {
		return err
	}
	c.ID, c.Revision, c.Name = row.ID, row.Revision, row.Name
	return nil
}
func (s *Collections) Matching(id int64) ([]Collection, error) {
	rows, err := s.rows.matching(id)
	if err != nil {
		return nil, err
	}
	result := make([]Collection, 0, len(rows))
	for _, row := range rows {
		c := Collection{ID: row.ID, Revision: row.Revision, Name: row.Name, Series: []SeriesRef{}}
		for _, key := range row.Books {
			var member SeriesRef
			if err := json.Unmarshal([]byte(key), &member); err != nil {
				return nil, err
			}
			c.Series = append(c.Series, member)
		}
		result = append(result, c)
	}
	return result, nil
}
func (s *Collections) Delete(id, revision int64) error {
	return s.rows.Delete(id, revision)
}

func (c *Collections) RemoveLibraryMembers(tx *sql.Tx, id string) error {
	_, err := tx.Exec(`UPDATE collections SET revision=revision+1, modified_at=?, books=(
 SELECT json_group_array(value) FROM (
 SELECT value FROM json_each(books) WHERE json_extract(value,'$.libraryId')<>? ORDER BY key
 )) WHERE EXISTS (SELECT 1 FROM json_each(books) WHERE json_extract(value,'$.libraryId')=?)`, time.Now().UnixNano(), id, id)
	return err
}
