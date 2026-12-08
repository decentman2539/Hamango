package catalog

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestSeriesMetadataScopedAndPersistent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	s, err := OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	root := t.TempDir()
	fixture(t, root, "Moon/01.cbz")
	lib, err := Load(root, s.db)
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	fixture(t, other, "Moon/02.cbz")
	if _, err = lib.AddLibrary("Other", other); err != nil {
		t.Fatal(err)
	}
	if _, err = lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	ref := SeriesRef{LibraryID: 1, Series: "Moon"}
	want := SeriesMetadata{Summary: "A journey", Publisher: "Small Press", Language: "zh", Status: "ONGOING"}
	if err = s.SaveSeriesMetadata(ref, want); err != nil {
		t.Fatal(err)
	}
	if _, err = lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	read, err := OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	got, err := read.SeriesMetadata(ref)
	if err != nil || got != want {
		t.Fatal(got, err)
	}
	got, err = read.SeriesMetadata(SeriesRef{LibraryID: 2, Series: "Moon"})
	if err != nil || got != (SeriesMetadata{}) {
		t.Fatal(got, err)
	}
	if err = s.SaveSeriesMetadata(SeriesRef{LibraryID: 2, Series: "Absent"}, want); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}
