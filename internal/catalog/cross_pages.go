package catalog

import (
	"database/sql"
	"errors"
	"sort"

	"hamango/internal/crosspage"
)

const CrossPageAlgorithmVersion = crosspage.AlgorithmVersion

// CrossPage is an administrator-confirmed pair of adjacent original pages.
// Coordinates remain in the archive; the reader only uses the rendered URL.
type CrossPage struct {
	BookID      string  `json:"-"`
	FileVersion string  `json:"fileVersion"`
	FirstPage   int     `json:"firstPage"`
	SecondPage  int     `json:"secondPage"`
	Direction   string  `json:"direction"`
	LeftCrop    int     `json:"leftCrop"`
	RightCrop   int     `json:"rightCrop"`
	OffsetY     int     `json:"offsetY"`
	Gap         int     `json:"gap"`
	Confidence  float64 `json:"confidence"`
	Algorithm   string  `json:"algorithm,omitempty"`
}

const crossPageSchema = `CREATE TABLE IF NOT EXISTS cross_pages(
 book_id TEXT NOT NULL,
 file_version TEXT NOT NULL,
 first_page INTEGER NOT NULL CHECK(first_page>0),
 second_page INTEGER NOT NULL CHECK(second_page=first_page+1),
 direction TEXT NOT NULL CHECK(direction IN ('ltr','rtl')),
 left_crop INTEGER NOT NULL DEFAULT 0 CHECK(left_crop>=0),
 right_crop INTEGER NOT NULL DEFAULT 0 CHECK(right_crop>=0),
 offset_y INTEGER NOT NULL DEFAULT 0 CHECK(offset_y BETWEEN -64 AND 64),
 gap INTEGER NOT NULL DEFAULT 0 CHECK(gap BETWEEN 0 AND 64),
 confidence REAL NOT NULL CHECK(confidence>=0 AND confidence<=1),
	algorithm TEXT NOT NULL DEFAULT 'cross-page-v1',
 PRIMARY KEY(book_id,file_version,first_page,second_page)
) WITHOUT ROWID;`

func initCrossPages(db *sql.DB) error {
	if _, err := db.Exec(crossPageSchema); err != nil {
		return err
	}
	var present bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('cross_pages') WHERE name='algorithm')").Scan(&present); err != nil {
		return err
	}
	if !present {
		_, err := db.Exec("ALTER TABLE cross_pages ADD COLUMN algorithm TEXT NOT NULL DEFAULT 'cross-page-v1'")
		return err
	}
	return nil
}

func (lib *Library) CrossPages(bookID, version string) ([]CrossPage, error) {
	rows, err := lib.sourceReader.Query(`SELECT book_id,file_version,first_page,second_page,direction,left_crop,right_crop,offset_y,gap,confidence,algorithm
		FROM cross_pages WHERE book_id=? AND file_version=? AND algorithm=? ORDER BY first_page`, bookID, version, CrossPageAlgorithmVersion)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]CrossPage, 0)
	for rows.Next() {
		var p CrossPage
		if err := rows.Scan(&p.BookID, &p.FileVersion, &p.FirstPage, &p.SecondPage, &p.Direction, &p.LeftCrop, &p.RightCrop, &p.OffsetY, &p.Gap, &p.Confidence, &p.Algorithm); err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

func (lib *Library) SaveCrossPage(page CrossPage) error {
	if page.BookID == "" || page.FileVersion == "" || page.FirstPage < 1 || page.SecondPage != page.FirstPage+1 {
		return errors.New("invalid cross-page pair")
	}
	if page.Direction != "ltr" && page.Direction != "rtl" {
		return errors.New("invalid cross-page direction")
	}
	if page.LeftCrop < 0 || page.RightCrop < 0 || page.OffsetY < -64 || page.OffsetY > 64 || page.Gap < 0 || page.Gap > 64 || page.Confidence < 0 || page.Confidence > 1 {
		return errors.New("invalid cross-page parameters")
	}
	var overlap bool
	if err := lib.db.QueryRow(`SELECT EXISTS(
		SELECT 1 FROM cross_pages
		WHERE book_id=? AND file_version=?
		  AND NOT (first_page=? AND second_page=?)
		  AND (first_page=? OR second_page=? OR first_page=? OR second_page=?))`,
		page.BookID, page.FileVersion, page.FirstPage, page.SecondPage,
		page.FirstPage, page.FirstPage, page.SecondPage, page.SecondPage).Scan(&overlap); err != nil {
		return err
	}
	if overlap {
		return errors.New("invalid cross-page overlap")
	}
	page.Algorithm = CrossPageAlgorithmVersion
	_, err := lib.db.Exec(`INSERT INTO cross_pages(book_id,file_version,first_page,second_page,direction,left_crop,right_crop,offset_y,gap,confidence,algorithm)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(book_id,file_version,first_page,second_page) DO UPDATE SET direction=excluded.direction,left_crop=excluded.left_crop,right_crop=excluded.right_crop,offset_y=excluded.offset_y,gap=excluded.gap,confidence=excluded.confidence,algorithm=excluded.algorithm`,
		page.BookID, page.FileVersion, page.FirstPage, page.SecondPage, page.Direction, page.LeftCrop, page.RightCrop, page.OffsetY, page.Gap, page.Confidence, page.Algorithm)
	return err
}

func (lib *Library) DeleteCrossPage(bookID, version string, first, second int) error {
	if second != first+1 || first < 1 {
		return errors.New("invalid cross-page pair")
	}
	_, err := lib.db.Exec("DELETE FROM cross_pages WHERE book_id=? AND file_version=? AND first_page=? AND second_page=?", bookID, version, first, second)
	return err
}

func (lib *Library) DeleteStaleCrossPages(bookID, version string) error {
	_, err := lib.db.Exec("DELETE FROM cross_pages WHERE book_id=? AND file_version<>?", bookID, version)
	return err
}

func sortCrossPages(pages []CrossPage) {
	sort.Slice(pages, func(i, j int) bool { return pages[i].FirstPage < pages[j].FirstPage })
}
