package reader

import (
	"database/sql"
	"encoding/json"
	"time"
)

type Progress struct{ db, reads *sql.DB }

func New(db *sql.DB) (*Progress, error) {
	return NewWithReader(db, db)
}

// NewWithReader lets HTTP reads see the last committed state while a scan writes.
func NewWithReader(db, reads *sql.DB) (*Progress, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS progress(user_id INTEGER NOT NULL, book_id TEXT NOT NULL, page INTEGER NOT NULL CHECK(page>0), PRIMARY KEY(user_id,book_id)) WITHOUT ROWID`)
	if err != nil {
		return nil, err
	}
	var present bool
	err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('progress') WHERE name='read_at')").Scan(&present)
	if err != nil {
		return nil, err
	}
	if !present {
		if _, err = db.Exec("ALTER TABLE progress ADD COLUMN read_at INTEGER NOT NULL DEFAULT 0"); err != nil {
			return nil, err
		}
	}
	err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('progress') WHERE name='block')").Scan(&present)
	if err != nil {
		return nil, err
	}
	if !present {
		if _, err = db.Exec("ALTER TABLE progress ADD COLUMN block INTEGER NOT NULL DEFAULT 0 CHECK(block>=0)"); err != nil {
			return nil, err
		}
	}
	err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('progress') WHERE name='device')").Scan(&present)
	if err != nil {
		return nil, err
	}
	if !present {
		if _, err = db.Exec("ALTER TABLE progress ADD COLUMN device TEXT NOT NULL DEFAULT '{}'"); err != nil {
			return nil, err
		}
	}
	_, err = db.Exec("CREATE INDEX IF NOT EXISTS progress_history ON progress(user_id,read_at DESC,book_id); CREATE TABLE IF NOT EXISTS reader_preferences(user_id INTEGER PRIMARY KEY,direction TEXT NOT NULL,scale TEXT NOT NULL)")
	if err != nil {
		return nil, err
	}
	err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('reader_preferences') WHERE name='swipe')").Scan(&present)
	if err != nil {
		return nil, err
	}
	if !present {
		_, err = db.Exec("ALTER TABLE reader_preferences ADD COLUMN swipe INTEGER NOT NULL DEFAULT 0")
	}
	if err != nil {
		return nil, err
	}
	if err := upgradeBackground(db); err != nil {
		return nil, err
	}
	err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('reader_preferences') WHERE name='layout')").Scan(&present)
	if err == nil && !present {
		_, err = db.Exec("ALTER TABLE reader_preferences ADD COLUMN layout TEXT NOT NULL DEFAULT 'single'")
	}
	if err != nil {
		return nil, err
	}
	err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('reader_preferences') WHERE name='paged_layout')").Scan(&present)
	if err == nil && !present {
		_, err = db.Exec("ALTER TABLE reader_preferences ADD COLUMN paged_layout TEXT NOT NULL DEFAULT 'single'")
	}
	if err != nil {
		return nil, err
	}
	err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('reader_preferences') WHERE name='continuous_scale')").Scan(&present)
	if err == nil && !present {
		_, err = db.Exec("ALTER TABLE reader_preferences ADD COLUMN continuous_scale TEXT NOT NULL DEFAULT 'width'")
	}
	if err != nil {
		return nil, err
	}
	err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('reader_preferences') WHERE name='page_gap')").Scan(&present)
	if err == nil && !present {
		_, err = db.Exec("ALTER TABLE reader_preferences ADD COLUMN page_gap INTEGER NOT NULL DEFAULT 0")
	}
	if err != nil {
		return nil, err
	}
	err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('reader_preferences') WHERE name='side_padding')").Scan(&present)
	if err == nil && !present {
		_, err = db.Exec("ALTER TABLE reader_preferences ADD COLUMN side_padding INTEGER NOT NULL DEFAULT 0")
	}
	if err != nil {
		return nil, err
	}
	err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('reader_preferences') WHERE name='animate')").Scan(&present)
	if err == nil && !present {
		_, err = db.Exec("ALTER TABLE reader_preferences ADD COLUMN animate INTEGER NOT NULL DEFAULT 0")
	}
	if err != nil {
		return nil, err
	}
	err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('reader_preferences') WHERE name='always_fullscreen')").Scan(&present)
	if err == nil && present {
		_, err = db.Exec("ALTER TABLE reader_preferences DROP COLUMN always_fullscreen")
	}
	return &Progress{db: db, reads: reads}, err
}

func upgradeBackground(db *sql.DB) error {
	const add = "ALTER TABLE reader_preferences ADD COLUMN background TEXT NOT NULL DEFAULT 'auto'"
	var def sql.NullString
	err := db.QueryRow("SELECT dflt_value FROM pragma_table_info('reader_preferences') WHERE name='background'").Scan(&def)
	if err == sql.ErrNoRows {
		_, err = db.Exec(add)
		return err
	}
	if err != nil || def.String != "'black'" {
		return err
	}
	// Older clients saved black even when only the layout changed. Changing
	// the column default marks the migration so a later choice of black sticks.
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`ALTER TABLE reader_preferences RENAME COLUMN background TO old_background;
		` + add + `;
		UPDATE reader_preferences SET background=old_background WHERE old_background!='black';
		ALTER TABLE reader_preferences DROP COLUMN old_background`); err != nil {
		return err
	}
	return tx.Commit()
}

func (p *Progress) Page(user int64, book string) (int, error) {
	page, err := p.RecordedPage(user, book)
	return max(1, page), err
}

// RecordedPage returns zero when this account has not read the book.
func (p *Progress) RecordedPage(user int64, book string) (int, error) {
	var page int
	err := p.reads.QueryRow("SELECT page FROM progress WHERE user_id=? AND book_id=?", user, book).Scan(&page)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return page, err
}
func (p *Progress) Reset(user int64, book string) error {
	_, err := p.db.Exec("DELETE FROM progress WHERE user_id=? AND book_id=?", user, book)
	return err
}

func (p *Progress) Save(user int64, book string, page int) error {
	return p.SaveLocation(user, book, Location{Page: page})
}

type Location struct {
	Page  int `json:"page"`
	Block int `json:"block"`
}

func (pos Location) WithinPages(total int) Location {
	if pos.Page > total {
		return Location{Page: total}
	}
	return pos
}

func (p *Progress) Location(user int64, book string) (Location, error) {
	var pos Location
	err := p.reads.QueryRow("SELECT page,block FROM progress WHERE user_id=? AND book_id=?", user, book).Scan(&pos.Page, &pos.Block)
	if err == sql.ErrNoRows {
		return Location{Page: 1}, nil
	}
	return pos, err
}

func (p *Progress) SaveLocation(user int64, book string, pos Location) error {
	return p.saveLocation(user, book, pos, nil)
}

type Device struct {
	FileVersion string `json:",omitempty"`
	Name        string
	ID          string
	Position    string  `json:",omitempty"`
	Percentage  float64 `json:",omitempty"`
}

func (p *Progress) DeviceLocation(user int64, book string) (Location, Device, time.Time, error) {
	var pos Location
	var readAt int64
	var raw string
	var device Device
	err := p.reads.QueryRow("SELECT page,block,device,read_at FROM progress WHERE user_id=? AND book_id=?", user, book).Scan(&pos.Page, &pos.Block, &raw, &readAt)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &device)
	}
	return pos, device, time.UnixMilli(readAt), err
}

func (p *Progress) SaveDeviceLocation(user int64, book string, pos Location, device Device) error {
	return p.saveLocation(user, book, pos, &device)
}

func (p *Progress) saveLocation(user int64, book string, pos Location, device *Device) error {
	raw := []byte("{}")
	if device != nil {
		var err error
		raw, err = json.Marshal(device)
		if err != nil {
			return err
		}
	}
	_, err := p.db.Exec(`INSERT INTO progress(user_id,book_id,page,block,read_at,device) VALUES(?,?,?,?,?,?)
 ON CONFLICT(user_id,book_id) DO UPDATE SET page=excluded.page,block=excluded.block,read_at=excluded.read_at,device=CASE
 WHEN ? AND progress.page=excluded.page AND progress.block=excluded.block AND json_extract(progress.device,'$.Position') IS NOT NULL
 THEN progress.device ELSE excluded.device END`, user, book, pos.Page, pos.Block, time.Now().UnixMilli(), string(raw), device == nil)
	return err
}

func (p *Progress) MarkSeries(user int64, library string, series string, completed bool) error {
	if !completed {
		_, err := p.db.Exec(`DELETE FROM progress WHERE user_id=? AND book_id IN
   (SELECT id FROM series_members WHERE library_id=? AND series=?)`, user, library, series)
		return err
	}
	_, err := p.db.Exec(`INSERT INTO progress(user_id,book_id,page,block,read_at)
  SELECT ?,id,pages,0,? FROM series_members WHERE library_id=? AND series=?
  ON CONFLICT(user_id,book_id) DO UPDATE SET page=excluded.page,block=0,device='{}',read_at=excluded.read_at
  WHERE progress.page<>excluded.page OR progress.block<>0`, user, time.Now().UnixMilli(), library, series)
	return err
}

func (p *Progress) RemoveLibraryProgress(tx *sql.Tx, id string) error {
	_, err := tx.Exec("DELETE FROM progress WHERE book_id IN (SELECT id FROM volume_identity WHERE library_id=?)", id)
	return err
}

func (p *Progress) RemoveOfflineProgress(tx *sql.Tx, ids string) error {
	_, err := tx.Exec("DELETE FROM progress WHERE book_id IN (SELECT value FROM json_each(?))", ids)
	return err
}

func RemoveReaderProgress(tx *sql.Tx, id int64) error {
	if _, err := tx.Exec("DELETE FROM progress WHERE user_id=?", id); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM reader_preferences WHERE user_id=?", id)
	return err
}
