package catalog

type SeriesReading struct {
	CoverID   string `json:"coverId"`
	Modified  string `json:"modified"`
	Completed int    `json:"completed"`
	Total     int    `json:"total"`
	BookID    string `json:"bookId"`
	Page      int    `json:"page"`
}

// SeriesReading selects the most recently opened unfinished book, then the first unread one.
func (s *Tags) SeriesReading(ref SeriesRef, user int64) (SeriesReading, error) {
	var entry SeriesReading
	err := s.db.QueryRow(`WITH visible(library_id,series) AS (VALUES(?,?)), volumes AS (
 SELECT s.id,s.title,s.modified,s.pages,p.page,p.read_at
 FROM shelf s LEFT JOIN progress p ON p.book_id=s.id AND p.user_id=?
 JOIN visible USING(library_id,series)
 ), cover AS (SELECT id,modified FROM visible JOIN shelf ON id=`+seriesCoverID+`),
 next AS (SELECT id,page FROM volumes WHERE page IS NULL OR page<pages
 ORDER BY (page IS NOT NULL) DESC,read_at DESC,`+volumeOrder+` LIMIT 1)
 SELECT cover.id,cover.modified,(SELECT count(*) FROM volumes WHERE page>=pages),
 (SELECT count(*) FROM volumes),coalesce(next.id,''),coalesce(next.page,0)
 FROM cover LEFT JOIN next ON true`, ref.LibraryID, ref.Series, user).Scan(&entry.CoverID, &entry.Modified, &entry.Completed, &entry.Total, &entry.BookID, &entry.Page)
	return entry, err
}
