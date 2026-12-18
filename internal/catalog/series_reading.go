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
	err := s.reads.QueryRow(`WITH visible(library_id,series) AS (VALUES(?,?)), recorded AS (
 SELECT s.id,s.title,s.volume_key,`+lastPageSQL("s")+` AS pages,p.page,p.read_at FROM visible
 JOIN series_members s USING(library_id,series) JOIN progress p ON p.book_id=s.id AND p.user_id=?3
 ), cover AS (SELECT id,modified FROM visible JOIN shelf ON id=`+seriesCoverID+`),
 ongoing AS (SELECT id,page FROM recorded WHERE page<pages
 ORDER BY read_at DESC,`+volumeOrder+` LIMIT 1),
 counts AS (SELECT count(*) AS completed FROM recorded WHERE page>=pages)
 SELECT cover.id,cover.modified,counts.completed,
 (SELECT count(*) FROM series_members WHERE library_id=?1 AND series=?2),
 coalesce(ongoing.id,(SELECT id FROM series_members WHERE library_id=?1 AND series=?2
 AND NOT EXISTS (SELECT 1 FROM progress WHERE user_id=?3 AND book_id=series_members.id)
 ORDER BY `+volumeOrder+` LIMIT 1),''),
 coalesce(ongoing.page,0) FROM cover CROSS JOIN counts LEFT JOIN ongoing ON true`, ref.LibraryID, ref.Series, user).Scan(&entry.CoverID, &entry.Modified, &entry.Completed, &entry.Total, &entry.BookID, &entry.Page)
	return entry, err
}
