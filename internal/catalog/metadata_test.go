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

func TestSearchFollowsWriterEditsAndUpgradesCachedBooks(t *testing.T) {
	root := t.TempDir()
	metadataBook(t, filepath.Join(root, "vol.cbz"), "Moon", "Élodie")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	store := Tags{db: db}
	check := func(term string, want int) {
		t.Helper()
		result, err := store.Shelf(ShelfFilter{Libraries: []int64{1}, Limit: 24, Search: term})
		if err != nil || result.Total != want || len(result.Items) != want {
			t.Fatalf("search %q: %+v %v", term, result, err)
		}
	}
	check("ÉLODIE", 1)
	writer := "林舟"
	if _, err = lib.SetMetadata(lib.List()[0].ID, MetadataEdit{Writer: &writer}); err != nil {
		t.Fatal(err)
	}
	check("élodie", 0)
	check(writer, 1)
	if _, err = db.Exec("UPDATE shelf SET search='moon vol'"); err != nil {
		t.Fatal(err)
	}
	_, report, err := LoadWithReport(root, db)
	if err != nil || report.Opened != 0 {
		t.Fatal(report, err)
	}
	check(writer, 1)
}

func TestMetadataWarningSurvivesReload(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "vol.cbz")
	metadataBook(t, file, "<", "Author")
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, opened := range []int{1, 0} {
		_, report, err := LoadWithReport(root, db)
		if err != nil || report.Books != 1 || report.Opened != opened || len(report.Errors) != 1 {
			t.Fatal(report, err)
		}
	}
	metadataBook(t, file, "Fixed title", "Author")
	lib, report, err := LoadWithReport(root, db)
	if err != nil || report.Opened != 1 || len(report.Errors) != 0 || lib.List()[0].Title != "Fixed title" {
		t.Fatal(report, err)
	}
}

func TestConcurrentScanAndFieldEdits(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "vol.cbz")
	metadataBook(t, file, "Original", "Original writer")
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	id := lib.List()[0].ID
	metadataBook(t, file, "Updated archive title", "New archive writer")
	title, writer := "Manual title", "Manual writer"
	start := make(chan struct{})
	done := make(chan error, 3)
	for field, value := range map[string]*string{"title": &title, "writer": &writer} {
		go func() {
			<-start
			_, err := lib.PatchMetadata(id, map[string]*string{field: value})
			done <- err
		}()
	}
	go func() {
		<-start
		_, err := lib.Refresh()
		done <- err
	}()
	close(start)
	for range 3 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	check := func() {
		t.Helper()
		book, ok := lib.Lookup(id)
		if !ok || book.Title != title || book.Writer != writer || book.ArchiveMetadata.Title != "Updated archive title" {
			t.Fatalf("unexpected metadata after scan and patches: %+v", book)
		}
		store := Tags{db: db}
		for _, term := range []string{title, writer} {
			result, err := store.Shelf(ShelfFilter{Libraries: []int64{1}, Limit: 24, Search: term})
			if err != nil || result.Total != 1 || len(result.Items) != 1 || result.Items[0].ID != id || result.Items[0].Title != title {
				t.Fatalf("shelf search %q: %+v %v", term, result, err)
			}
		}
	}
	check()
	lib, err = Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	check()
}
