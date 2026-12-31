package catalog

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestCrossPagesAreBoundToFileVersion(t *testing.T) {
	dir := t.TempDir()
	fixture(t, dir, "book.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(dir, db)
	if err != nil {
		t.Fatal(err)
	}
	book := lib.List()[0]
	item := CrossPage{BookID: book.ID, FileVersion: book.FileVersion(), FirstPage: 1, SecondPage: 2, Direction: "rtl", LeftCrop: 2, RightCrop: 1, OffsetY: 1, Gap: 4, Confidence: .86}
	if err := lib.SaveCrossPage(item); err != nil {
		t.Fatal(err)
	}
	if err := lib.SaveCrossPage(CrossPage{BookID: book.ID, FileVersion: book.FileVersion(), FirstPage: 2, SecondPage: 3, Direction: "rtl", Confidence: .8}); err == nil {
		t.Fatal("overlapping cross-page pairs must be rejected")
	}
	got, err := lib.CrossPages(book.ID, book.FileVersion())
	if err != nil || len(got) != 1 || got[0].Direction != "rtl" || got[0].Gap != 4 {
		t.Fatalf("cross pages = %+v, %v", got, err)
	}
	stale, err := lib.CrossPages(book.ID, "other-version")
	if err != nil || len(stale) != 0 {
		t.Fatalf("stale cross pages = %+v, %v", stale, err)
	}
	if err := lib.DeleteCrossPage(book.ID, book.FileVersion(), 1, 2); err != nil {
		t.Fatal(err)
	}
	got, err = lib.CrossPages(book.ID, book.FileVersion())
	if err != nil || len(got) != 0 {
		t.Fatalf("deleted cross pages = %+v, %v", got, err)
	}
}
