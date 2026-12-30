package catalog

import (
	"archive/zip"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"hamango/internal/archive"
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
	if _, err = w.Write([]byte("<ComicInfo><Title>" + title + "</Title><Writer>" + writer + "</Writer><Number>2.5</Number><Year>2024</Year><Month>2</Month><Day>29</Day></ComicInfo>")); err != nil {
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
	if book.Title != "Original" || book.Number != "2.5" || book.ReleaseDate != "2024-02-29" {
		t.Fatalf("import: %+v", book)
	}
	invalid, chosenDate := "2025-02-29", "2025-03-01"
	if _, err := lib.PatchMetadata(book.ID, map[string]*string{"releaseDate": &invalid}); err == nil {
		t.Fatal("accepted invalid release date")
	}
	book, err = lib.PatchMetadata(book.ID, map[string]*string{"releaseDate": &chosenDate})
	if err != nil || book.ReleaseDate != chosenDate {
		t.Fatalf("override release date: %q, %v", book.ReleaseDate, err)
	}
	book, err = lib.PatchMetadata(book.ID, map[string]*string{"releaseDate": nil})
	if err != nil || book.ReleaseDate != "2024-02-29" {
		t.Fatalf("restore release date: %q, %v", book.ReleaseDate, err)
	}

	colorist, cleared := "Ada, Jo", ""
	book, err = lib.PatchMetadata(book.ID, map[string]*string{"colorist": &colorist, "inker": &cleared})
	if err != nil || book.Colorist != colorist || book.Edits.Inker == nil || book.Inker != "" {
		t.Fatalf("creator overrides: %+v %v", book, err)
	}
	store := &Tags{db: db, reads: db}
	for _, scope := range []string{lib.primaryID, testOtherLibrary} {
		creators, err := store.ShelfCreators(context.Background(), []string{scope}, "")
		if err != nil || (scope == lib.primaryID && len(creators) != 3) || (scope == testOtherLibrary && len(creators) != 0) {
			t.Fatalf("creator options in library %s: %+v %v", scope, creators, err)
		}
	}

	filter := ShelfFilter{Libraries: []string{lib.primaryID}, Limit: 24, AnyCreators: []archive.Creator{{Role: "colorist", Name: "ada"}}}
	page, err := store.Shelf(context.Background(), filter)
	if err != nil || page.Total != 1 {
		t.Fatalf("colorist match: %+v %v", page, err)
	}
	filter.AnyCreators[0].Role = "writer"
	page, err = store.Shelf(context.Background(), filter)
	if err != nil || page.Total != 0 {
		t.Fatalf("writer must not match colorist: %+v %v", page, err)
	}

	writers := "Writer A, Writer B"
	if _, err := lib.PatchMetadata(book.ID, map[string]*string{"writer": &writers}); err != nil {
		t.Fatal(err)
	}
	for name, total := range map[string]int{"writer a": 1, "WRITER B": 1, writers: 1, "Ada": 0} {
		page, err := store.Shelf(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID}, Limit: 24, Writer: name})
		if err != nil || page.Total != total {
			t.Fatalf("writer filter %q: %+v %v", name, page, err)
		}
	}
	options, err := store.WriterSuggestions(context.Background(), []string{lib.primaryID}, "", "writer")
	if err != nil || len(options) != 2 || options[0] != "writer a" || options[1] != "writer b" {
		t.Fatalf("writer suggestions: %v %v", options, err)
	}
	if _, err := lib.PatchMetadata(book.ID, map[string]*string{"writer": nil}); err != nil {
		t.Fatal(err)
	}

	if _, err := db.Exec("DROP TRIGGER shelf_delete_creators; DROP TABLE book_creators; DROP TABLE creator_index_migration"); err != nil {
		t.Fatal(err)
	}
	lib, err = Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	creators, err := store.ShelfCreators(context.Background(), []string{lib.primaryID}, "")
	if err != nil || len(creators) != 3 || creators[0].Name != "Ada" || creators[0].Role != "colorist" {
		t.Fatalf("creators after upgrade before scan: %+v %v", creators, err)
	}

	lib, err = Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	book = lib.List()[0]
	if book.Colorist != colorist || book.Edits.Inker == nil || book.Inker != "" {
		t.Fatalf("persisted creator overrides: %+v", book)
	}
	book, err = lib.PatchMetadata(book.ID, map[string]*string{"colorist": nil})
	if err != nil || book.Edits.Colorist != nil || book.Colorist != "" || book.Edits.Inker == nil {
		t.Fatalf("restore archive colorist: %+v %v", book, err)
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
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	db := store.db
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	check := func(term string, want int) {
		t.Helper()
		result, err := store.Shelf(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID}, Limit: 24, Search: term})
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
	if _, err = db.Exec("DROP INDEX shelf_by_writer; ALTER TABLE shelf DROP COLUMN writer_key; UPDATE shelf SET search='moon vol'"); err != nil {
		t.Fatal(err)
	}
	_, report, err := LoadWithReport(root, db)
	if err != nil || report.Opened != 0 {
		t.Fatal(report, err)
	}
	check(writer, 1)
	for name, want := range map[string]int{" 林舟 ": 1, "林": 0, "Élodie": 0} {
		page, err := store.Shelf(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID}, Limit: 24, Writer: name})
		if err != nil || page.Total != want || len(page.Items) != want {
			t.Fatalf("writer filter %q after upgrade: %+v, %v", name, page, err)
		}
	}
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
	store, err := OpenTags(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	db := store.db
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
		for _, term := range []string{title, writer} {
			result, err := store.Shelf(context.Background(), ShelfFilter{Libraries: []string{lib.primaryID}, Limit: 24, Search: term})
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

func TestRefreshMetadataUsesIndexedBooksAndKeepsLocks(t *testing.T) {
	root := t.TempDir()
	filename := filepath.Join(root, "Existing.cbz")
	metadataBook(t, filename, "Original", "Writer A")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "metadata.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	old := lib.List()[0]
	title := "Locked"
	if _, err := lib.SetMetadata(old.ID, MetadataEdit{Title: &title}); err != nil {
		t.Fatal(err)
	}
	metadataBook(t, filename, "New", "Writer B")
	metadataBook(t, filepath.Join(root, "Undiscovered.cbz"), "Undiscovered", "Writer C")
	report, err := lib.RefreshLibraryMetadata(context.Background(), lib.primaryID)
	if err != nil || report.Opened != 1 || len(report.Errors) != 0 {
		t.Fatal(report, err)
	}
	updated, ok := lib.Lookup(old.ID)
	if !ok || updated.Title != title || updated.Writer != "Writer B" || len(lib.List()) != 1 || updated.version != old.version {
		t.Fatalf("unexpected catalog: %+v", lib.List())
	}
}

func TestAnalyzeLibraryUpdatesIndexedPageCount(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "One.cbz")
	metadataBook(t, path, "Original", "Writer")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	old := lib.List()[0]
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, name := range []string{"1.png", "2.png"} {
		if _, err := z.Create(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	fixture(t, root, "Undiscovered.cbz")
	report, err := lib.AnalyzeLibrary(context.Background(), lib.primaryID)
	if err != nil || report.Opened != 1 || len(report.Errors) != 0 {
		t.Fatal(report, err)
	}
	updated, ok := lib.Lookup(old.ID)
	if !ok || updated.Pages != 2 || updated.version == old.version || len(lib.List()) != 1 {
		t.Fatal(lib.List())
	}
}
