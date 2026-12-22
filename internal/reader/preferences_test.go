package reader

import (
	"database/sql"
	_ "github.com/mattn/go-sqlite3"
	"testing"
)

func TestUpgradeRemovesOnlyStoredFullscreen(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE reader_preferences(user_id INTEGER PRIMARY KEY, direction TEXT NOT NULL,
		scale TEXT NOT NULL, animate INTEGER NOT NULL DEFAULT 0, always_fullscreen INTEGER NOT NULL DEFAULT 0);
		INSERT INTO reader_preferences VALUES(1,'rtl','height',1,1)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		p, err := New(db)
		if err != nil {
			t.Fatal(err)
		}
		got, err := p.Preferences(1)
		if err != nil || got.Direction != "rtl" || got.Scale != "height" || !got.Animate {
			t.Fatal(got, err)
		}
		if err := p.SetPreferences(1, got); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('reader_preferences') WHERE name='always_fullscreen'").Scan(&count); err != nil || count != 0 {
		t.Fatal("obsolete fullscreen preference remains", count, err)
	}
}

func TestBackgroundUpgrade(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE reader_preferences(user_id INTEGER PRIMARY KEY,direction TEXT NOT NULL,scale TEXT NOT NULL,background TEXT NOT NULL DEFAULT 'black');
		INSERT INTO reader_preferences VALUES(1,'rtl','screen','black'),(2,'ltr','height','white'),(3,'rtl','width','gray')`)
	if err != nil {
		t.Fatal(err)
	}
	for _, first := range []string{"auto", "black"} {
		p, err := New(db)
		if err != nil {
			t.Fatal(err)
		}
		for i, want := range []string{first, "white", "gray", "auto"} {
			got, err := p.Preferences(int64(i + 1))
			if err != nil || got.Background != want {
				t.Fatalf("reader %d: want %s, got %+v: %v", i+1, want, got, err)
			}
			if i == 0 {
				got.Background = "black"
			}
			if err := p.SetPreferences(int64(i+1), got); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestPreferencesBelongToReader(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	want := Preferences{Direction: "rtl", Scale: "width", Swipe: true, Background: "white", Layout: "cover", PagedLayout: "cover", ContinuousScale: "original"}
	if err := p.SetPreferences(1, want); err != nil {
		t.Fatal(err)
	}
	if err := p.SetPreferences(1, Preferences{Direction: "rtl", Scale: "bad"}); err == nil {
		t.Fatal("invalid scale saved")
	}
	bad := want
	bad.Background = "blue"
	if err := p.SetPreferences(1, bad); err != ErrPreferences {
		t.Fatal("invalid background accepted", err)
	}
	actual, err := p.Preferences(1)
	if err != nil || actual != want {
		t.Fatal(actual, err)
	}
	want.Layout = "webtoon"
	if err := p.SetPreferences(1, want); err != nil {
		t.Fatal(err)
	}
	actual, err = p.Preferences(1)
	if err != nil || actual != want {
		t.Fatal(actual, err)
	}
	other, err := p.Preferences(2)
	if err != nil || other.Direction != "ltr" || other.Scale != "screen" || other.Swipe || other.Background != "auto" || other.Layout != "single" || other.ContinuousScale != "width" {
		t.Fatal(other, err)
	}
}
