package access

import (
	"database/sql"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestShelfPreferencesDefaultsAndIsolation(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	accounts, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.Create("one@example.test", "test password", false); err != nil {
		t.Fatal(err)
	}
	if err := accounts.Create("two@example.test", "test password", false); err != nil {
		t.Fatal(err)
	}
	wantDefault := ShelfPreferences{VolumeSort: "series"}
	got, err := accounts.ShelfPreferences(1)
	if err != nil || got != wantDefault {
		t.Fatalf("default preferences = %#v, %v; want %#v", got, err, wantDefault)
	}
	want := ShelfPreferences{SeriesSort: "name-desc", VolumeSort: "updated-asc"}
	if err := accounts.SetShelfPreferences(1, want); err != nil {
		t.Fatal(err)
	}
	got, err = accounts.ShelfPreferences(1)
	if err != nil || got != want {
		t.Fatalf("saved preferences = %#v, %v; want %#v", got, err, want)
	}
	got, err = accounts.ShelfPreferences(2)
	if err != nil || got != wantDefault {
		t.Fatalf("other account preferences = %#v, %v; want %#v", got, err, wantDefault)
	}
}
