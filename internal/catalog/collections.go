package catalog

import (
	"database/sql"
	"encoding/json"
)

type SeriesRef struct {
	LibraryID int64  `json:"libraryId"`
	Series    string `json:"series"`
}
type Collection struct {
	ID       int64       `json:"id"`
	Revision int64       `json:"revision"`
	Name     string      `json:"name"`
	Series   []SeriesRef `json:"series"`
}

type Collections struct{ rows *ReadLists }

func NewCollections(db *sql.DB) (*Collections, error) {
	rows, err := newListStore(db, "collections")
	return &Collections{rows}, err
}
func (s *Collections) Save(c *Collection) error {
	row := ReadList{ID: c.ID, Revision: c.Revision, Name: c.Name}
	for _, series := range c.Series {
		if series.LibraryID <= 0 || series.Series == "" {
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
func (s *Collections) All() ([]Collection, error) {
	rows, err := s.rows.All()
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
	result, err := s.rows.db.Exec("DELETE FROM collections WHERE id=? AND revision=?", id, revision)
	if err != nil {
		return err
	}
	changes, err := result.RowsAffected()
	if err == nil && changes == 0 {
		return ErrStaleList
	}
	return err
}
