package catalog

import (
	"archive/zip"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func metadataBook(t *testing.T, file, title, writer string) {
	t.Helper()
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	if _, err = z.Create("1.png"); err != nil {
		t.Fatal(err)
	}
	w, err := z.Create("ComicInfo.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write([]byte("<ComicInfo><Title>" + title + "</Title><Writer>" + writer + "</Writer><Number>2.5</Number></ComicInfo>")); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestMetadataFollowsArchiveExceptLockedFields(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "vol.cbz")
	metadataBook(t, file, "Original", "Writer A")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	book := lib.List()[0]
	if book.Title != "Original" || book.Number != "2.5" {
		t.Fatalf("import: %+v", book)
	}
	chosen := "My title"
	if _, err = lib.SetMetadata(book.ID, MetadataEdit{Title: &chosen}); err != nil {
		t.Fatal(err)
	}
	metadataBook(t, file, "Updated archive title", "Writer B")
	lib, err = Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	book = lib.List()[0]
	if book.Title != chosen || book.Writer != "Writer B" {
		t.Fatalf("reimport: %+v", book)
	}
	book, err = lib.SetMetadata(book.ID, MetadataEdit{})
	if err != nil || book.Title != "Updated archive title" {
		t.Fatalf("unlock: %+v %v", book, err)
	}
}
