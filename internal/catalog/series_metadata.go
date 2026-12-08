package catalog

import (
	"database/sql"
	"errors"
)

type SeriesMetadata struct {
	Summary   string `json:"summary"`
	Publisher string `json:"publisher"`
	Language  string `json:"language"`
	Status    string `json:"status"`
}

const seriesMetadataSchema = `CREATE TABLE IF NOT EXISTS series_metadata (
 library_id INTEGER NOT NULL, series TEXT NOT NULL, summary TEXT NOT NULL,
 publisher TEXT NOT NULL, language TEXT NOT NULL, status TEXT NOT NULL,
 PRIMARY KEY(library_id,series)) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS series_covers(library_id INTEGER NOT NULL,series TEXT NOT NULL,book_id TEXT NOT NULL,
 PRIMARY KEY(library_id,series)) WITHOUT ROWID;`

var ErrSeriesStatus = errors.New("无效的系列状态")

func (s *Tags) SeriesMetadata(ref SeriesRef) (SeriesMetadata, error) {
	var m SeriesMetadata
	err := s.db.QueryRow(`SELECT coalesce(m.summary,''),coalesce(m.publisher,''),coalesce(m.language,''),coalesce(m.status,'')
 FROM shelf s LEFT JOIN series_metadata m USING(library_id,series)
 WHERE s.library_id=? AND s.series=? LIMIT 1`, ref.LibraryID, ref.Series).Scan(&m.Summary, &m.Publisher, &m.Language, &m.Status)
	return m, err
}

func (s *Tags) SaveSeriesMetadata(ref SeriesRef, m SeriesMetadata) error {
	switch m.Status {
	case "", "ONGOING", "ENDED", "ABANDONED", "HIATUS":
	default:
		return ErrSeriesStatus
	}
	result, err := s.db.Exec(`INSERT INTO series_metadata(library_id,series,summary,publisher,language,status)
 SELECT ?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM shelf WHERE library_id=? AND series=?)
 ON CONFLICT(library_id,series) DO UPDATE SET summary=excluded.summary,publisher=excluded.publisher,
 language=excluded.language,status=excluded.status`, ref.LibraryID, ref.Series, m.Summary, m.Publisher, m.Language, m.Status, ref.LibraryID, ref.Series)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}
