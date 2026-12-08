package catalog

import (
	"archive/zip"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func fixture(t *testing.T, dir, name string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(file)
	if _, err = z.Create("1.png"); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRefreshNestedSeries(t *testing.T) {
	dir := t.TempDir()
	fixture(t, dir, "A/01.cbz")
	fixture(t, dir, "B/01.zip")
	if err := os.WriteFile(filepath.Join(dir, "broken.cbz"), []byte("bad"), 0644); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(dir, db)
	if err != nil {
		t.Fatal(err)
	}
	books := lib.List()
	if len(books) != 2 || books[0].ID == books[1].ID || books[0].Series != "A" || books[1].Series != "B" {
		t.Fatalf("books: %+v", books)
	}
	if err := os.Remove(filepath.Join(dir, "broken.cbz")); err != nil {
		t.Fatal(err)
	}
	report, err := lib.Refresh()
	if err != nil || report.Opened != 0 {
		t.Fatalf("unchanged: %+v %v", report, err)
	}
	fixture(t, dir, "A/02.cbz")
	report, err = lib.Refresh()
	if err != nil || report.Opened != 1 || len(lib.List()) != 3 {
		t.Fatalf("addition: %+v %v", report, err)
	}
}

func TestSeparateLibraryVolumes(t *testing.T) {
	primary, second := t.TempDir(), t.TempDir()
	fixture(t, primary, "Series/Book.cbz")
	fixture(t, second, "Series/Book.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(primary, db)
	if err != nil {
		t.Fatal(err)
	}
	original := lib.List()[0].ID
	if _, err = lib.AddLibrary("Second", second); err != nil {
		t.Fatal(err)
	}
	reopened, err := Load(primary, db)
	if err != nil {
		t.Fatal(err)
	}
	books := reopened.List()
	if len(books) != 2 || books[0].ID != original || books[1].ID == original || books[0].LibraryID == books[1].LibraryID {
		t.Fatalf("books: %+v", books)
	}
}
