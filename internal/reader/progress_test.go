package reader

import (
	"database/sql"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestHistoryMigratesAndSeparatesReaders(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec("CREATE TABLE progress(user_id INTEGER, book_id TEXT, page INTEGER, PRIMARY KEY(user_id,book_id)); INSERT INTO progress VALUES(1,'old',3)")
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, write := range []struct {
		user int64
		book string
		page int
	}{{1, "new", 1}, {2, "private", 2}, {1, "new", 2}} {
		if err := p.Save(write.user, write.book, write.page); err != nil {
			t.Fatal(err)
		}
	}
	for _, check := range []struct {
		id       string
		page     int
		migrated bool
	}{{"old", 3, true}, {"new", 2, false}} {
		pos, _, readAt, err := p.DeviceLocation(1, check.id)
		if err != nil || pos.Page != check.page || (readAt.UnixMilli() == 0) != check.migrated {
			t.Fatalf("history %+v, %v, %v", pos, readAt, err)
		}
	}
	if _, _, _, err := p.DeviceLocation(1, "private"); err != sql.ErrNoRows {
		t.Fatal("unexpected private history", err)
	}
}

func TestResetProgressOnlyForCurrentReader(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []int64{1, 2} {
		if err := p.Save(user, "book", 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Reset(1, "book"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		user int64
		want int
	}{{1, 0}, {2, 1}} {
		got, err := p.RecordedPage(tc.user, "book")
		if err != nil || got != tc.want {
			t.Fatalf("user %d: %d %v", tc.user, got, err)
		}
	}
}

func TestLocationIsAtomicWithPage(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.SaveLocation(1, "book", Location{Page: 3, Block: 19}); err != nil {
		t.Fatal(err)
	}
	got, err := p.Location(1, "book")
	if err != nil || got != (Location{3, 19}) {
		t.Fatal(got, err)
	}
	other, err := p.Location(2, "book")
	if err != nil || other != (Location{1, 0}) {
		t.Fatal(other, err)
	}
	if err = p.Save(1, "book", 4); err != nil {
		t.Fatal(err)
	}
	got, err = p.Location(1, "book")
	if err != nil || got != (Location{4, 0}) {
		t.Fatal(got, err)
	}
}

func TestMarkSeriesScopedToReaderAndLibrary(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("CREATE TABLE series_members(id TEXT PRIMARY KEY,library_id TEXT,series TEXT,pages INTEGER); INSERT INTO series_members VALUES('a','A0000001','Moon',5),('b','A0000001','Moon',3),('c','B0000002','Moon',8)")
	if err != nil {
		t.Fatal(err)
	}
	if err = p.Save(2, "a", 2); err != nil {
		t.Fatal(err)
	}
	if err = p.MarkSeries(1, "A0000001", "Moon", true); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		book string
		want int
	}{{"a", 5}, {"b", 3}, {"c", 0}} {
		page, err := p.RecordedPage(1, tc.book)
		if err != nil || page != tc.want {
			t.Fatal(tc, page, err)
		}
	}
	if err = p.MarkSeries(1, "A0000001", "Moon", false); err != nil {
		t.Fatal(err)
	}
	if got, err := p.RecordedPage(2, "a"); err != nil || got != 2 {
		t.Fatal(got, err)
	}
	if got, err := p.RecordedPage(1, "a"); err != nil || got != 0 {
		t.Fatal(got, err)
	}
}

func TestDeviceLocationUsesStoredReadingTime(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.Save(1, "book", 2); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE progress SET read_at=1700000000123 WHERE user_id=1"); err != nil {
		t.Fatal(err)
	}
	pos, _, readAt, err := p.DeviceLocation(1, "book")
	if err != nil || pos.Page != 2 || readAt.Unix() != 1700000000 {
		t.Fatal(pos, readAt, err)
	}
}

func TestWebResumePreservesExactDevicePositionUntilBlockChanges(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	location := Location{Page: 2, Block: 3}
	device := Device{Name: "Tablet", Position: "/body/DocFragment[2]/body/p[3]/text().17", Percentage: .65, FileVersion: "v1"}
	if err := p.SaveDeviceLocation(1, "epub", location, device); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		location Location
		want     Device
	}{
		{location, device},
		{Location{Page: 2, Block: 4}, Device{}},
		{location, Device{}},
	} {
		if err := p.SaveLocation(1, "epub", step.location); err != nil {
			t.Fatal(err)
		}
		pos, got, _, err := p.DeviceLocation(1, "epub")
		if err != nil || pos != step.location || got != step.want {
			t.Fatalf("location %+v, device %+v, error %v", pos, got, err)
		}
	}
}
