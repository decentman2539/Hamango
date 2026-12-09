package reader

import (
	"database/sql"
	_ "github.com/mattn/go-sqlite3"
	"testing"
)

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
	if err != nil || other.Direction != "ltr" || other.Scale != "screen" || other.Swipe || other.Background != "black" || other.Layout != "single" || other.ContinuousScale != "width" {
		t.Fatal(other, err)
	}
}
