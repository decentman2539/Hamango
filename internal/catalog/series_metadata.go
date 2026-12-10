package catalog

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

type SeriesLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type SeriesMetadata struct {
	Genres           []string     `json:"genres"`
	Links            []SeriesLink `json:"links"`
	AlternateTitles  []string     `json:"alternateTitles"`
	ReadingDirection string       `json:"readingDirection"`
	TotalBookCount   *int         `json:"totalBookCount"`
	AgeRating        *int         `json:"ageRating"`
	Summary          string       `json:"summary"`
	Publisher        string       `json:"publisher"`
	Language         string       `json:"language"`
	Status           string       `json:"status"`
}

const seriesMetadataSchema = `CREATE TABLE IF NOT EXISTS series_metadata (
 library_id INTEGER NOT NULL, series TEXT NOT NULL, summary TEXT NOT NULL,
 publisher TEXT NOT NULL, language TEXT NOT NULL, status TEXT NOT NULL, age_rating INTEGER CHECK(age_rating>=0), total_book_count INTEGER CHECK(total_book_count>0), reading_direction TEXT NOT NULL DEFAULT '', alternate_titles TEXT NOT NULL DEFAULT '[]', links TEXT NOT NULL DEFAULT '[]',
 PRIMARY KEY(library_id,series)) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS series_genres (
 library_id INTEGER NOT NULL, series TEXT NOT NULL, genre_key TEXT NOT NULL, name TEXT NOT NULL, position INTEGER NOT NULL,
 PRIMARY KEY(library_id,series,genre_key)) WITHOUT ROWID;
 CREATE INDEX IF NOT EXISTS series_genres_by_key ON series_genres(genre_key,library_id,series);
 CREATE TABLE IF NOT EXISTS series_covers(library_id INTEGER NOT NULL,series TEXT NOT NULL,book_id TEXT NOT NULL,
 PRIMARY KEY(library_id,series)) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS series_artwork(library_id INTEGER NOT NULL,series TEXT NOT NULL,thumbnail BLOB NOT NULL,
 PRIMARY KEY(library_id,series)) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS series_artwork_candidates(id INTEGER PRIMARY KEY AUTOINCREMENT,library_id INTEGER NOT NULL,series TEXT NOT NULL,thumbnail BLOB NOT NULL,UNIQUE(library_id,series,thumbnail));
 INSERT OR IGNORE INTO series_artwork_candidates(library_id,series,thumbnail) SELECT library_id,series,thumbnail FROM series_artwork;`

// Match whole alias values independently so JSON punctuation never becomes searchable.
const seriesAliasMatches = `SELECT m.library_id,m.series FROM series_metadata m
 JOIN json_each(m.alternate_titles) alias WHERE instr(CASE
 WHEN length(CAST(alias.value AS BLOB))=length(alias.value) THEN lower(alias.value)
 ELSE unicode_lower(alias.value) END,?)>0`

var ErrSeriesTotalBookCount = errors.New("预计总卷数必须是正整数")

var ErrSeriesAgeRating = errors.New("年龄分级必须是非负整数")

var ErrSeriesDirection = errors.New("无效的阅读方向")

var ErrSeriesLink = errors.New("链接需要名称及有效的 HTTP 或 HTTPS 地址")

var ErrSeriesStatus = errors.New("无效的系列状态")

func validSeriesStatus(status string) bool {
	switch status {
	case "ONGOING", "ENDED", "ABANDONED", "HIATUS":
		return true
	}
	return false
}

func (s *Tags) SeriesMetadata(ref SeriesRef) (SeriesMetadata, error) {
	var m SeriesMetadata
	var titles, links, genres string
	err := s.db.QueryRow(`SELECT coalesce(m.summary,''),coalesce(m.publisher,''),coalesce(m.language,''),coalesce(m.status,''),m.age_rating,m.total_book_count,coalesce(m.reading_direction,''),coalesce(m.alternate_titles,'[]'),coalesce(m.links,'[]'),
 (SELECT json_group_array(name) FROM (SELECT name FROM series_genres g
 WHERE g.library_id=s.library_id AND g.series=s.series ORDER BY position))
 FROM shelf s LEFT JOIN series_metadata m USING(library_id,series)
 WHERE s.library_id=? AND s.series=? LIMIT 1`, ref.LibraryID, ref.Series).Scan(&m.Summary, &m.Publisher, &m.Language, &m.Status, &m.AgeRating, &m.TotalBookCount, &m.ReadingDirection, &titles, &links, &genres)
	if err == nil {
		err = json.Unmarshal([]byte(titles), &m.AlternateTitles)
	}
	if err == nil && links != "[]" {
		err = json.Unmarshal([]byte(links), &m.Links)
	}
	if err == nil && genres != "[]" {
		err = json.Unmarshal([]byte(genres), &m.Genres)
	}
	if len(m.AlternateTitles) == 0 {
		m.AlternateTitles = nil
	}
	return m, err
}

func (s *Tags) SaveSeriesMetadata(ref SeriesRef, m SeriesMetadata) error {
	if m.AgeRating != nil && *m.AgeRating < 0 {
		return ErrSeriesAgeRating
	}
	if m.TotalBookCount != nil && *m.TotalBookCount <= 0 {
		return ErrSeriesTotalBookCount
	}
	switch m.ReadingDirection {
	case "", "ltr", "rtl", "vertical", "webtoon":
	default:
		return ErrSeriesDirection
	}
	if m.Status != "" && !validSeriesStatus(m.Status) {
		return ErrSeriesStatus
	}
	titles := make([]string, 0, len(m.AlternateTitles))
	seen := make(map[string]bool, len(m.AlternateTitles))
	for _, title := range m.AlternateTitles {
		title = strings.TrimSpace(title)
		if title != "" && !seen[title] {
			seen[title] = true
			titles = append(titles, title)
		}
	}
	encoded, err := json.Marshal(titles)
	if err != nil {
		return err
	}
	links := make([]SeriesLink, 0, len(m.Links))
	for _, link := range m.Links {
		link.Label = strings.TrimSpace(link.Label)
		link.URL = strings.TrimSpace(link.URL)
		parsed, err := url.Parse(link.URL)
		if err != nil || link.Label == "" || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return ErrSeriesLink
		}
		links = append(links, link)
	}
	encodedLinks, err := json.Marshal(links)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT INTO series_metadata(library_id,series,summary,publisher,language,status,age_rating,total_book_count,reading_direction,alternate_titles,links)
 SELECT ?,?,?,?,?,?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM shelf WHERE library_id=? AND series=?)
 ON CONFLICT(library_id,series) DO UPDATE SET summary=excluded.summary,publisher=excluded.publisher,
 language=excluded.language,status=excluded.status,age_rating=excluded.age_rating,total_book_count=excluded.total_book_count,reading_direction=excluded.reading_direction,alternate_titles=excluded.alternate_titles,links=excluded.links`, ref.LibraryID, ref.Series, m.Summary, m.Publisher, m.Language, m.Status, m.AgeRating, m.TotalBookCount, m.ReadingDirection, string(encoded), string(encodedLinks), ref.LibraryID, ref.Series)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	if _, err := tx.Exec("DELETE FROM series_genres WHERE library_id=? AND series=?", ref.LibraryID, ref.Series); err != nil {
		return err
	}
	seenGenres := make(map[string]bool, len(m.Genres))
	for position, name := range m.Genres {
		name = strings.TrimSpace(name)
		key := strings.ToLower(name)
		if key == "" || seenGenres[key] {
			continue
		}
		seenGenres[key] = true
		if _, err := tx.Exec(`INSERT INTO series_genres(library_id,series,genre_key,name,position)
 VALUES(?,?,?,?,?)`, ref.LibraryID, ref.Series, key, name, position); err != nil {
			return err
		}
	}
	return tx.Commit()
}
