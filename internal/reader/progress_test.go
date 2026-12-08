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
	h, err := p.History(1)
	if err != nil || len(h) != 2 || h[0].BookID != "new" || h[0].Page != 2 || h[0].ReadAt == 0 || h[1].Page != 3 || h[1].ReadAt != 0 {
		t.Fatalf("history %+v, %v", h, err)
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
