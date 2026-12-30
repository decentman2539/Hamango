package catalog

import (
	"archive/zip"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"hamango/internal/scan"
)

func fixture(t testing.TB, dir, name string) {
	t.Helper()
	archiveFixture(t, dir, name, "")
}

func archiveFixture(t testing.TB, dir, name, comment string) {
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
	if err = z.SetComment(comment); err != nil {
		t.Fatal(err)
	}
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
	unchanged, err := lib.Refresh()
	if err != nil || unchanged.Opened != 0 || len(unchanged.Errors) != 1 || !strings.Contains(unchanged.Errors[0], "broken.cbz") {
		t.Fatalf("unchanged damaged file: %+v %v", unchanged, err)
	}
	fixture(t, dir, "broken.cbz")
	repaired, err := lib.Refresh()
	if err != nil || repaired.Opened != 1 || len(repaired.Errors) != 0 || repaired.Books != 3 {
		t.Fatalf("repaired archive: %+v %v", repaired, err)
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
	if _, err = lib.AddLibrary("Second", second, true); err != nil {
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

func TestLibraryStatsFollowPublishedBooks(t *testing.T) {
	root, second := t.TempDir(), t.TempDir()
	for _, name := range []string{"Moon.cbz", "Moon/01.cbz", "Moon/02.cbz", "Loose.cbz"} {
		fixture(t, root, name)
	}
	fixture(t, second, "Moon/01.cbz")
	file, err := os.Stat(filepath.Join(root, "Moon.cbz"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	other, err := lib.AddLibrary("Other", second, false)
	if err != nil {
		t.Fatal(err)
	}
	empty, err := lib.AddLibrary("Empty", t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	want := []LibraryStats{
		{ID: lib.primaryID, Name: "我的书库", Path: root, Books: 4, Series: 1, Bytes: 4 * file.Size(), Pages: 4},
		{ID: empty.ID, Name: "Empty", Path: empty.Path},
		{ID: other.ID, Name: "Other", Path: other.Path, Books: 1, Series: 1, Bytes: file.Size(), Pages: 1},
	}
	check := func() {
		t.Helper()
		got, err := lib.LibraryStats()
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("got %+v, %v, want %+v", got, err, want)
		}
	}
	check()
	if !lib.SeriesLookup()(SeriesRef{lib.primaryID, "Loose"}) {
		t.Fatal("loose books must still be discoverable by series reference")
	}
	if err := os.Remove(filepath.Join(second, "Moon/01.cbz")); err != nil {
		t.Fatal(err)
	}
	renamed := "Renamed"
	if _, err := lib.UpdateLibrary(other.ID, LibraryPatch{Name: &renamed}); err != nil {
		t.Fatal(err)
	}
	want[2].Name = renamed
	check() // Renames take effect immediately, file changes only after publication.
	adVolume(t, second, "Moon/01.cbz", 3)
	if _, err := lib.ScanLibrary(other.ID, false); err != nil {
		t.Fatal(err)
	}
	file, err = os.Stat(filepath.Join(second, "Moon/01.cbz"))
	if err != nil {
		t.Fatal(err)
	}
	want[2].Bytes, want[2].Pages = file.Size(), 3
	check()
	// Moving a volume out of a directory can preserve its ID and series name.
	if err := os.Rename(filepath.Join(second, "Moon/01.cbz"), filepath.Join(second, "Moon.cbz")); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.ScanLibrary(other.ID, false); err != nil {
		t.Fatal(err)
	}
	want[2].Series = 0
	check()
}

func TestStartupOnlyOpensChangedArchives(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "Moon/01.cbz")
	fixture(t, root, "Moon/02.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, first, err := LoadWithReport(root, db)
	if err != nil || first.Opened != 2 || first.OpenReasons["unindexed"] != 2 {
		t.Fatal(first, err)
	}
	original := lib.List()[0]
	title := "Custom"
	if _, err = lib.SetMetadata(original.ID, MetadataEdit{Title: &title}); err != nil {
		t.Fatal(err)
	}
	lib, second, err := LoadWithReport(root, db)
	if err != nil || second.Opened != 0 || second.Books != 2 {
		t.Fatal(second, err)
	}
	got := lib.List()[0]
	if got.Title != title || got.Added != original.Added || got.ArchiveMetadata.Title != "01" || got.FileVersion() != original.FileVersion() {
		t.Fatal(got)
	}
	if err = os.Remove(got.Path); err != nil {
		t.Fatal(err)
	}
	fixture(t, root, "Moon/03.cbz")
	lib, third, err := LoadWithReport(root, db)
	if err != nil || third.Opened != 1 || third.OpenReasons["unindexed"] != 1 || third.Books != 2 {
		t.Fatal(third, err)
	}
	if moved, ok := lib.Lookup(original.ID); !ok || moved.Source != "Moon/03.cbz" || moved.Title != title {
		t.Fatal("identical replacement at new path should retain the missing volume and its edited title", moved)
	}
}

func TestRenameLibraries(t *testing.T) {
	dir := t.TempDir()
	fixture(t, dir, "A/01.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(dir, db)
	if err != nil {
		t.Fatal(err)
	}
	book := lib.List()[0]
	second, err := lib.AddLibrary("Second", t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id   string
		name string
		ok   bool
	}{
		{lib.primaryID, " First ", true}, {second.ID, "First", false}, {lib.primaryID, " ", false}, {"unknown", "Unknown", false}, {second.ID, "Other", true},
	} {
		if _, err := lib.UpdateLibrary(tc.id, LibraryPatch{Name: &tc.name}); (err == nil) != tc.ok {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
	lib, err = Load(dir, db)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := lib.Sources()
	if err != nil || len(sources) != 2 || sources[0].Name != "First" || sources[1].Name != "Other" || sources[1].ID != second.ID || lib.List()[0].ID != book.ID {
		t.Fatalf("sources %+v, err %v", sources, err)
	}
}

func TestOfflineLibraryKeepsCatalogue(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	fixture(t, other, "Moon/01.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lib.AddLibrary("Moon", other, true); err != nil {
		t.Fatal(err)
	}
	old := lib.List()[0]
	custom := "My Moon"
	if _, err = lib.SetMetadata(old.ID, MetadataEdit{Title: &custom}); err != nil {
		t.Fatal(err)
	}
	offline := filepath.Join(t.TempDir(), "offline")
	if err = os.Rename(other, offline); err != nil {
		t.Fatal(err)
	}
	fixture(t, root, "Sun/02.cbz")
	lib, report, err := LoadWithReport(root, db)
	if err != nil || len(report.Errors) != 1 || report.Books != 2 || report.Opened != 1 {
		t.Fatalf("offline: %+v %v", report, err)
	}
	got, ok := lib.Lookup(old.ID)
	if !ok || got.Title != custom || got.Added != old.Added {
		t.Fatalf("cached book: %+v", got)
	}
	if err = os.Rename(offline, other); err != nil {
		t.Fatal(err)
	}
	report, err = lib.Refresh()
	if err != nil || len(report.Errors) != 0 || report.Opened != 0 || report.Books != 2 {
		t.Fatalf("online: %+v %v", report, err)
	}
	if err = os.Remove(old.Path); err != nil {
		t.Fatal(err)
	}
	report, err = lib.Refresh()
	if err != nil || report.Books != 1 {
		t.Fatalf("deleted: %+v %v", report, err)
	}
}

func TestUnreadableSubdirectoryKeepsLibrarySnapshot(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	fixture(t, root, "Z/old.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lib.AddLibrary("Other", other, true); err != nil {
		t.Fatal(err)
	}
	old := lib.List()[0]
	fixture(t, root, "A/new.cbz")
	fixture(t, other, "new.cbz")
	blocked := filepath.Join(root, "Z")
	if err := os.Chmod(blocked, 0); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chmod(blocked, 0755); err != nil {
			t.Error(err)
		}
	}()
	if _, err := os.ReadDir(blocked); err == nil {
		t.Skip("process can read directories without permission bits")
	} else if !os.IsPermission(err) {
		t.Fatal(err)
	}

	report, err := lib.Refresh()
	if err != nil || len(report.Errors) != 1 || report.Books != 2 || report.Opened != 1 {
		t.Fatalf("partial walk: %+v, %v", report, err)
	}
	if _, ok := lib.Lookup(old.ID); !ok {
		t.Fatal("cached volume disappeared")
	}
	lib, report, err = LoadWithReport(root, db)
	if err != nil || len(report.Errors) != 1 || report.Books != 2 || report.Opened != 0 {
		t.Fatalf("restart during partial walk: %+v, %v", report, err)
	}
	if _, ok := lib.Lookup(old.ID); !ok {
		t.Fatal("cached volume did not survive restart")
	}
	if err := os.Chmod(blocked, 0755); err != nil {
		t.Fatal(err)
	}
	report, err = lib.Refresh()
	if err != nil || len(report.Errors) != 0 || report.Books != 3 || report.Opened != 1 {
		t.Fatalf("recovered walk: %+v, %v", report, err)
	}
	if _, ok := lib.Lookup(old.ID); !ok {
		t.Fatal("recovered volume changed identity")
	}
}

func TestScanErrorsIdentifyLibrary(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	name := "North"
	if _, err = lib.UpdateLibrary(lib.primaryID, LibraryPatch{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if _, err = lib.AddLibrary("South", other, true); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, other} {
		if err := os.WriteFile(filepath.Join(dir, "01.cbz"), []byte("damaged"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	report, err := lib.Refresh()
	if err != nil || len(report.Errors) != 2 {
		t.Fatal(report, err)
	}
	for i, name := range []string{"North", "South"} {
		if !strings.Contains(report.Errors[i], name) || !strings.Contains(report.Errors[i], "01.cbz") {
			t.Fatal(report.Errors)
		}
	}
}

func TestDefaultLibraryOfflineAtRestart(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	fixture(t, root, "Moon/01.cbz")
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
	if _, err = lib.AddLibrary("Sun", other, true); err != nil {
		t.Fatal(err)
	}
	offline := filepath.Join(t.TempDir(), "offline")
	if err = os.Rename(root, offline); err != nil {
		t.Fatal(err)
	}
	fixture(t, other, "Sun/02.cbz")
	lib, report, err := LoadWithReport(root, db)
	if err != nil || report.Books != 2 || report.Opened != 1 || len(report.Errors) != 1 {
		t.Fatalf("restart: %+v, %v", report, err)
	}
	if book, ok := lib.Lookup(old.ID); !ok || book.Added != old.Added {
		t.Fatalf("cached book: %+v", book)
	}
	if err = os.Rename(offline, root); err != nil {
		t.Fatal(err)
	}
	report, err = lib.Refresh()
	if err != nil || report.Books != 2 || report.Opened != 0 || len(report.Errors) != 0 {
		t.Fatalf("recovery: %+v, %v", report, err)
	}
}

func TestRefreshPreservesSubsecondModification(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "01.cbz")
	path := filepath.Join(root, "01.cbz")
	stamp := time.Unix(1700000000, 100000000)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	before := lib.List()[0]
	later := stamp.Add(200 * time.Millisecond)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	report, err := lib.Refresh()
	if err != nil || report.Opened != 1 {
		t.Fatal(report, err)
	}
	var modified string
	if err := db.QueryRow("SELECT modified FROM shelf WHERE id=?", before.ID).Scan(&modified); err != nil {
		t.Fatal(err)
	}
	if modified == before.Modified || modified != later.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("before %s, after %s", before.Modified, modified)
	}
}

func TestCopiedVolumeKeepsIndependentTagsAfterReload(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "Original.cbz")
	path := filepath.Join(t.TempDir(), "catalog.db")
	tags, err := OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer tags.Close()
	lib, err := Load(root, tags.db)
	if err != nil {
		t.Fatal(err)
	}
	original := lib.List()[0].ID
	if err := tags.Replace(original, []string{"favorite"}); err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile(filepath.Join(root, "Original.cbz"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Copy.cbz"), content, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(root, tags.db)
	if err != nil {
		t.Fatal(err)
	}
	books := reloaded.List()
	if len(books) != 2 || books[0].ID == books[1].ID {
		t.Fatalf("expected two independent volumes, got %+v", books)
	}
	matches, err := tags.Shelf(context.Background(), ShelfFilter{Libraries: []string{books[0].LibraryID}, Tags: []string{"favorite"}, Limit: 24})
	if err != nil || matches.Total != 1 || len(matches.Items) != 1 || matches.Items[0].ID != original {
		t.Fatalf("favorite books after copying: %+v, %v", matches, err)
	}
}

func TestOfflineEmptyPrimaryAllowsSecondaryScan(t *testing.T) {
	root, secondary := t.TempDir(), t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "books.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lib.AddLibrary("Second", secondary, true); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	fixture(t, secondary, "New.cbz")
	lib, report, err := LoadWithReport(root, db)
	if err != nil || len(report.Errors) != 1 || report.Opened != 1 || len(lib.List()) != 1 {
		t.Fatalf("secondary scan with primary offline: %+v, %v", report, err)
	}
}

func TestOldAnalysisSurvivesOfflineUpgrade(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "Moon/01.cbz")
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
	if _, err := db.Exec("UPDATE archive_analysis SET metadata=json_set(metadata,'$.Version',1)"); err != nil {
		t.Fatal(err)
	}
	offline := filepath.Join(t.TempDir(), "offline")
	if err := os.Rename(root, offline); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		var report scan.Report
		lib, report, err = LoadWithReport(root, db)
		if err != nil || report.Books != 1 || report.Opened != 0 || len(report.Errors) != 1 {
			t.Fatalf("offline restart %d: %+v %v", i, report, err)
		}
		book, ok := lib.Lookup(old.ID)
		if !ok || book.Pages != old.Pages || book.Title != old.Title || book.Source != old.Source {
			t.Fatalf("offline book: %+v", book)
		}
	}
	if err := os.Rename(offline, root); err != nil {
		t.Fatal(err)
	}
	report, err := lib.Refresh()
	if err != nil || report.Opened != 1 || len(report.Errors) != 0 {
		t.Fatalf("recovery: %+v %v", report, err)
	}
	_, report, err = LoadWithReport(root, db)
	if err != nil || report.Opened != 0 || report.Books != 1 {
		t.Fatalf("restart: %+v %v", report, err)
	}
}

func TestAddLibraryIndexesOnlyNewSourceAndCanRetry(t *testing.T) {
	root, second := t.TempDir(), t.TempDir()
	fixture(t, root, "Old.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	fixture(t, root, "Pending.cbz")
	fixture(t, second, "New.cbz")
	if _, err := db.Exec("CREATE TRIGGER fail_index BEFORE INSERT ON shelf BEGIN SELECT RAISE(ABORT,'index failed'); END"); err != nil {
		t.Fatal(err)
	}
	source, err := lib.AddLibrary("Second", second, true)
	if err == nil {
		t.Fatal("expected index failure")
	}
	sources, err := lib.Sources()
	if err != nil || len(sources) != 2 || sources[1] != source || len(lib.List()) != 1 {
		t.Fatalf("failed scan lost registration: %+v, %v", sources, err)
	}
	if _, err := db.Exec("DROP TRIGGER fail_index"); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.ScanLibrary(source.ID, false); err != nil {
		t.Fatal(err)
	}
	books := lib.List()
	if len(books) != 2 || books[1].LibraryID != source.ID || books[1].Source != "New.cbz" {
		t.Fatalf("unexpected initial scan: %+v", books)
	}
	report, err := lib.Refresh()
	if err != nil || report.Opened != 1 || report.Books != 3 {
		t.Fatalf("full scan: %+v, %v", report, err)
	}
}

func TestAddLibraryDoesNotLoadOtherLibraryEdits(t *testing.T) {
	root, second := t.TempDir(), t.TempDir()
	fixture(t, root, "Existing.cbz")
	fixture(t, second, "New.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	original := lib.List()[0]
	if _, err := db.Exec("INSERT INTO metadata_edits(book_id,fields) VALUES(?,?)", original.ID, "["); err != nil {
		t.Fatal(err)
	}
	source, err := lib.AddLibrary("Second", second, true)
	if err != nil {
		t.Fatal(err)
	}
	books := lib.List()
	if len(books) != 2 || books[0].ID != original.ID || books[1].LibraryID != source.ID {
		t.Fatalf("unexpected volumes after adding library: %+v", books)
	}
}

func TestRegisteredLibraryKeepsOneScanThroughImageProcessing(t *testing.T) {
	_, lib, covers, _ := sampleBooks(t, 1, 1)
	jobs, err := scan.NewJobs(lib.db, lib.db, lib.ScanLibraryWithProgress)
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.Wait()
	lib.ConfigureImageSearch(t.TempDir(), jobs)
	dir := t.TempDir()
	fixture(t, dir, "first.cbz")
	source, job, err := lib.RegisterLibrary(jobs, "First", dir, false, true)
	if err != nil {
		t.Fatal(err)
	}
	jobs.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, err := jobs.Status(ctx, job)
	if err != nil || status == nil || status.Progress == nil || status.Progress.Phase != "waitingPages" {
		t.Fatalf("first scan not awaiting its pages: %+v, %v", status, err)
	}
	// Admin actions and another registration must not wait on a page read.
	entered, resume, done := make(chan struct{}, 1), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		lib.RunImageSearch(ctx, testWorkPages(func(ctx context.Context, b Book, _ int) ([]byte, error) {
			if b.LibraryID != source.ID {
				t.Error("unexpected book in page phase", b.LibraryID)
			}
			entered <- struct{}{}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-resume:
				return workImage(42, 8, false), nil
			}
		}))
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("page processing did not start")
	}
	other := t.TempDir()
	results := make(chan error, 3)
	go func() { results <- covers.ClearCache(ctx, "all", source.ID) }()
	go func() {
		name := "Renamed"
		_, err := lib.UpdateLibrary(source.ID, LibraryPatch{Name: &name})
		results <- err
	}()
	go func() {
		added, _, err := lib.RegisterLibrary(jobs, "Second", other, true, false)
		if err == nil {
			jobs.Wait()
			err = lib.RemoveLibrary(added.ID, covers.RemoveLibraryCovers)
		}
		results <- err
	}()
	for range 3 {
		select {
		case err := <-results:
			if err != nil {
				t.Error(err)
			}
		case <-ctx.Done():
			t.Fatal("library management blocked by page processing")
		}
	}
	close(resume)
	awaitIndex(t, func() bool {
		status, err := jobs.Status(ctx, job)
		return err == nil && status != nil && status.State == "done"
	})
	history, total, err := jobs.History(ctx, scan.HistoryWindow{})
	if err != nil || total != 2 || len(history) != 2 || history[1].ID != job || history[1].Report.Indexed != 1 {
		t.Fatalf("expected one scan per registration: %+v, %v", history, err)
	}
	sources, err := lib.Sources()
	if err != nil || len(sources) != 2 || sources[1].Name != "Renamed" || !sources[1].ImageSearch || sources[1].AutoCollections {
		t.Fatalf("incorrect settings after concurrent edits: %+v, %v", sources, err)
	}
}

func TestAddLibraryUnderFilesystemRoot(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(dir, db)
	if err != nil {
		t.Fatal(err)
	}
	// Register the filesystem root without walking it during setup.
	root := filepath.VolumeName(dir) + string(filepath.Separator)
	if _, err := db.Exec("UPDATE library_roots SET path=? WHERE is_primary=1", root); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.AddLibrary("Nested", dir, true); err == nil {
		t.Fatal("allowed a second library under the filesystem root")
	}
}

func TestOfflineScanRetainsInvalidArchiveVersion(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "Good.cbz")
	if err := os.WriteFile(filepath.Join(root, "Damaged.cbz"), []byte("invalid"), 0644); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	offline := filepath.Join(t.TempDir(), "offline")
	if err := os.Rename(root, offline); err != nil {
		t.Fatal(err)
	}
	report, err := lib.Refresh()
	if err != nil || report.Books != 1 || len(report.Errors) != 1 {
		t.Fatalf("offline: %+v %v", report, err)
	}
	report, err = lib.Scan(true)
	if err != nil || report.Books != 1 || len(report.Errors) != 1 {
		t.Fatalf("retry offline: %+v %v", report, err)
	}
	if err := os.Rename(offline, root); err != nil {
		t.Fatal(err)
	}
	report, err = lib.Refresh()
	if err != nil || report.Opened != 0 || len(report.Errors) != 1 || !strings.Contains(report.Errors[0], "Damaged.cbz") {
		t.Fatalf("unchanged after remount: %+v %v", report, err)
	}
	report, err = lib.Scan(true)
	if err != nil || report.Opened != 1 || report.OpenReasons["retry"] != 1 || len(report.Errors) != 1 || !strings.Contains(report.Errors[0], "Damaged.cbz") {
		t.Fatalf("retry online: %+v %v", report, err)
	}
}

func TestAmbiguousRenamedCopiesKeepOriginalReadingLists(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "A.cbz")
	data, err := os.ReadFile(filepath.Join(root, "A.cbz"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "B.cbz"), data, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "books.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	original := lib.List()
	lists, err := NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	list := ReadList{Name: "Favorites", Books: []string{original[1].ID, original[0].ID}}
	if err := lists.Save(&list); err != nil {
		t.Fatal(err)
	}
	move := func(from, to string) {
		t.Helper()
		if err := os.Rename(filepath.Join(root, from), filepath.Join(root, to)); err != nil {
			t.Fatal(err)
		}
	}
	checkMembers := func(want []string) {
		t.Helper()
		ids, err := lists.MemberIDs(list.ID, 0, false, []string{lib.primaryID})
		if err != nil || !slices.Equal(ids, want) {
			t.Fatalf("members %v, want %v: %v", ids, want, err)
		}
	}
	move("A.cbz", "C.cbz")
	move("B.cbz", "D.cbz")
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	checkMembers(nil)
	move("D.cbz", "B.cbz")
	move("C.cbz", "A.cbz")
	if _, err := Load(root, db); err != nil {
		t.Fatal(err)
	}
	checkMembers(list.Books)
}

func TestChangedBookTemporarilyUnreadable(t *testing.T) {
	for _, ext := range []string{"cbz", "pdf"} {
		t.Run(ext, func(t *testing.T) { checkUnreadableBook(t, ext) })
	}
}

func checkUnreadableBook(t *testing.T, ext string) {
	root := t.TempDir()
	if ext == "pdf" {
		raw, err := os.ReadFile("../archive/testdata/colors.pdf")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "01.pdf"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	} else {
		fixture(t, root, "Moon/01.cbz")
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(lib.List()) != 1 {
		t.Fatal("initial scan failed")
	}
	old := lib.List()[0]
	modified := old.version.Modified.Add(time.Second)
	if err := os.Chtimes(old.Path, modified, modified); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(old.Path, 0); err != nil {
		t.Fatal(err)
	}
	if f, err := os.Open(old.Path); err == nil {
		f.Close()
		t.Skip("process can read a mode-000 file")
	}
	fixture(t, root, "Moon/02.cbz")
	report, err := lib.Refresh()
	if err != nil || report.Books != 2 || len(report.Errors) != 1 {
		t.Fatalf("unreadable: %+v, %v", report, err)
	}
	if got, ok := lib.Lookup(old.ID); !ok || got.FileVersion() != old.FileVersion() {
		t.Fatal("lost previous analysis")
	}
	if err := os.Chmod(old.Path, 0600); err != nil {
		t.Fatal(err)
	}
	report, err = lib.Refresh()
	if err != nil || report.OpenReasons["changed"] != 1 || len(report.Errors) != 0 {
		t.Fatalf("restored: %+v, %v", report, err)
	}
}

func TestPDFAnalyzerUnavailableDuringRefresh(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "Colors.pdf")
	raw, err := os.ReadFile("../archive/testdata/colors.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(lib.List()) != 1 {
		t.Fatal("expected initial PDF scan to succeed")
	}
	old := lib.List()[0]
	modified := old.version.Modified.Add(time.Second)
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	binPath := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	report, err := lib.Refresh()
	if err != nil || len(report.Errors) != 1 {
		t.Fatalf("missing pdfinfo: %+v, %v", report, err)
	}
	if got, ok := lib.Lookup(old.ID); !ok || got.FileVersion() != old.FileVersion() {
		t.Fatal("missing pdfinfo removed the previous PDF analysis")
	}
	t.Setenv("PATH", binPath)
	report, err = lib.Refresh()
	if err != nil || report.OpenReasons["changed"] != 1 || len(report.Errors) != 0 {
		t.Fatalf("restored pdfinfo: %+v, %v", report, err)
	}
}

func BenchmarkKOReaderDuplicateLookup(b *testing.B) {
	const copies = 5000
	lib := Library{books: make([]Book, copies), byID: make(map[string]int, copies), documents: newBookRefs()}
	for i := range copies {
		id := fmt.Sprint(i)
		lib.books[i] = Book{ID: id, LibraryID: testLibrary}
		lib.byID[id] = i
		lib.documents.add("same", id)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := lib.DocumentBook("same", func(string) bool { return true }); err != ErrAmbiguousDocument {
			b.Fatal("expected ambiguous document")
		}
	}
}

func BenchmarkUnchangedLibraryScan(b *testing.B) { benchmarkUnchangedScan(b, false, false) }

func BenchmarkUnchangedEditedLibraryScan(b *testing.B) { benchmarkUnchangedScan(b, true, false) }

func BenchmarkRestoredLibraryScan(b *testing.B) { benchmarkUnchangedScan(b, true, true) }

func benchmarkUnchangedScan(b *testing.B, edited, restored bool) {
	root := b.TempDir()
	data, err := os.ReadFile("../archive/testdata/panels.epub")
	if err != nil {
		b.Fatal(err)
	}
	for i := range 1000 {
		// ZIP readers allow a short preamble. Give every sample a distinct device ID.
		file := append([]byte(fmt.Sprintf("%08d", i)), data...)
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("%04d.epub", i)), file, 0600); err != nil {
			b.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite3", filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		b.Fatal(err)
	}
	var editedID string
	if edited {
		book := lib.List()[0]
		editedID = book.ID
		title := "手工书名"
		if _, err := lib.SetMetadata(book.ID, MetadataEdit{Title: &title}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if restored {
			b.StopTimer()
			lib, err = Open(root, db)
			if err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
		}
		report, err := lib.Refresh()
		if err != nil || report.Books != 1000 || report.Opened != 0 || len(report.Errors) > 0 {
			b.Fatalf("%+v %v", report, err)
		}
	}
	b.StopTimer()
	if edited {
		book, found := lib.Lookup(editedID)
		if !found || book.Title != "手工书名" {
			b.Fatal("edited title missing after scan")
		}
		var id string
		if err := db.QueryRow("SELECT id FROM shelf WHERE instr(search,?)>0", "手工书名").Scan(&id); err != nil || id != editedID {
			b.Fatalf("edited search result: %s, %v", id, err)
		}
	}

}

func TestLibraryIDsAreNotReusedAfterRestart(t *testing.T) {
	root, second := t.TempDir(), t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	first, err := lib.AddLibrary("Second", second, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM library_roots WHERE id=?", first.ID); err != nil {
		t.Fatal(err)
	}
	lib, err = Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	next, err := lib.AddLibrary("Second", second, true)
	if err != nil {
		t.Fatal(err)
	}
	if next.ID == first.ID {
		t.Fatalf("reused library ID: previous=%s next=%s", first.ID, next.ID)
	}
}

func TestRemoveLibraryRollsBackAndKeepsFiles(t *testing.T) {
	root, secondary := t.TempDir(), t.TempDir()
	fixture(t, root, "Kept.cbz")
	fixture(t, secondary, "Removed.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	source, err := lib.AddLibrary("Second", secondary, true)
	if err != nil {
		t.Fatal(err)
	}
	old := lib.List()[1]
	if err := lib.RemoveLibrary(source.ID, func(*sql.Tx, string) error { return sql.ErrTxDone }); err != sql.ErrTxDone {
		t.Fatal(err)
	}
	if _, ok := lib.Lookup(old.ID); !ok {
		t.Fatal("published an aborted removal")
	}
	if err := lib.RemoveLibrary(source.ID); err != nil {
		t.Fatal(err)
	}
	if len(lib.List()) != 1 {
		t.Fatal(lib.List())
	}
	if _, err := os.Stat(old.Path); err != nil {
		t.Fatal(err)
	}
	lib, err = Load(root, db)
	if err != nil || len(lib.List()) != 1 {
		t.Fatal(err)
	}
}

func TestScanAndRemoveLibraryConcurrently(t *testing.T) {
	root, secondary := t.TempDir(), t.TempDir()
	fixture(t, secondary, "Removed.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	source, err := lib.AddLibrary("Second", secondary, true)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	removed := make(chan error, 1)
	go func() {
		removed <- lib.RemoveLibrary(source.ID, func(*sql.Tx, string) error {
			close(entered)
			<-release
			return nil
		})
	}()
	select {
	case <-entered:
	case err := <-removed:
		t.Fatalf("removal did not enter cleanup: %v", err)
	}
	scanning := make(chan struct{})
	scanned := make(chan error, 1)
	go func() {
		close(scanning)
		_, err := lib.ScanLibrary(source.ID, false)
		scanned <- err
	}()
	<-scanning
	close(release)
	if err := <-removed; err != nil {
		t.Fatal(err)
	}
	if err := <-scanned; err != sql.ErrNoRows {
		t.Fatalf("scan of removed library: %v", err)
	}
	if len(lib.List()) != 0 {
		t.Fatal("scan restored removed books")
	}
	if _, err := os.Stat(filepath.Join(secondary, "Removed.cbz")); err != nil {
		t.Fatal(err)
	}
}

func TestDeepScanReopensUnchangedArchives(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "One.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	fixture(t, other, "Other.cbz")
	if _, err := lib.AddLibrary("Other", other, true); err != nil {
		t.Fatal(err)
	}
	book := lib.List()[0]
	lockedTitle := "手工标题"
	if _, err := lib.SetMetadata(book.ID, MetadataEdit{Title: &lockedTitle}); err != nil {
		t.Fatal(err)
	}
	ordinary, err := lib.ScanLibrary(lib.primaryID, false)
	if err != nil || ordinary.Opened != 0 {
		t.Fatal(ordinary, err)
	}
	deep, err := lib.DeepScanLibrary(context.Background(), lib.primaryID)
	if err != nil || deep.Books != 1 || deep.Opened != 1 || deep.OpenReasons["forced"] != 1 {
		t.Fatal(deep, err)
	}
	updated, ok := lib.Lookup(book.ID)
	if !ok || updated.Title != lockedTitle || len(lib.List()) != 2 {
		t.Fatalf("deep scan changed identity, locked title or other library: %+v", lib.List())
	}

}

func TestOpenRestoresReadableSnapshot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "books")
	fixture(t, root, "Series/Volume.cbz")
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	id := lib.List()[0].ID
	title := "Edited title"
	if _, err := lib.SetMetadata(id, MetadataEdit{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+"-offline"); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	book, ok := restored.Lookup(id)
	if !ok || book.Title != title || book.Series != "Series" || restored.Version() == "" {
		t.Fatalf("incomplete restored snapshot: %+v", book)
	}
}

func TestStartupSnapshotRejectsChangedRoot(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "Volume.cbz")
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := Load(root, db); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		root string
		want bool
	}{{root, true}, {t.TempDir(), false}} {
		lib, err := Open(tc.root, db)
		if err != nil {
			t.Fatal(err)
		}
		ready, err := lib.StartupSnapshotReady()
		if err != nil || ready != tc.want {
			t.Fatalf("snapshot ready = %v, %v; want %v", ready, err, tc.want)
		}
	}
}

func TestLibraryScanSchedulePersists(t *testing.T) {
	root := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "schedule.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	want := scan.Plan{Mode: "weekly", Time: "03:00", Weekdays: scan.Weekdays{7}}
	if got, err := lib.ScanSchedule(); err != nil || got != want {
		t.Fatalf("default: %+v, %v", got, err)
	}
	for _, plan := range []scan.Plan{
		{Mode: "weekly", Time: "23:55", Weekdays: scan.Weekdays{1, 5, 7}},
		{Mode: "monthly", Time: "08:05", Week: 2, Weekday: 2},
		{Mode: "monthly", Time: "03:00", Week: -1, Weekday: 7},
		{Mode: "off"},
	} {
		if err := lib.SetScanSchedule(plan); err != nil {
			t.Fatal(err)
		}
		if err := lib.SetScanSchedule(scan.Plan{Mode: "interval", Minutes: -2}); err == nil {
			t.Fatal("invalid interval accepted")
		}
		lib, err = Open(root, db)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := lib.ScanSchedule(); err != nil || got != plan {
			t.Fatalf("reopened: %+v, %v; want %+v", got, err, plan)
		}
	}
}

func TestInitialScanPublishesReadableVolumeBeforeCompletion(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "01.cbz")
	fixture(t, root, "02.cbz")
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	var firstID string
	report, err := lib.ScanLibraryWithProgress(context.Background(), "", false, func(p scan.Progress) {
		if p.Phase != "archives" || p.Processed != 1 {
			return
		}
		books := lib.List()
		if len(books) != 1 || books[0].Pages != 1 || books[0].digest == "" {
			t.Fatalf("expected first verified volume before scan completes, got %d", len(books))
		}
		firstID = books[0].ID
		var persisted int
		if err := db.QueryRow("SELECT count(*) FROM shelf WHERE id=?", firstID).Scan(&persisted); err != nil || persisted != 1 {
			t.Fatalf("checkpoint did not persist %s: %d, %v", firstID, persisted, err)
		}
		restored, err := Open(root, db)
		if err != nil {
			t.Fatal(err)
		}
		if book, ok := restored.Lookup(firstID); !ok || book.Source != "01.cbz" {
			t.Fatalf("checkpoint could not be restored: %+v", book)
		}
	})
	if err != nil || report.Books != 2 {
		t.Fatalf("scan: %+v, %v", report, err)
	}
	if firstID == "" {
		t.Fatal("first checkpoint was not observed")
	}
	if book, ok := lib.Lookup(firstID); !ok || book.Source != "01.cbz" {
		t.Fatalf("checkpoint identity changed: %+v", book)
	}
}

func TestInitialScanResumesFromCommittedVolume(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "01.cbz")
	fixture(t, root, "02.cbz")
	database := filepath.Join(t.TempDir(), "catalog.db")
	open := func() (*Library, *sql.DB) {
		t.Helper()
		db, err := sql.Open("sqlite3", database)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		lib, err := Open(root, db)
		if err != nil {
			t.Fatal(err)
		}
		return lib, db
	}
	lib, db := open()
	var firstID string
	interrupted := new(int)
	func() {
		defer func() {
			if value := recover(); value != interrupted {
				panic(value)
			}
		}()
		_, err := lib.ScanLibraryWithProgress(context.Background(), "", false, func(p scan.Progress) {
			if p.Phase == "archives" && p.Processed == 1 {
				books := lib.List()
				if len(books) != 1 {
					t.Fatalf("expected one committed volume, got %d", len(books))
				}
				firstID = books[0].ID
				panic(interrupted)
			}
		})
		t.Fatalf("scan unexpectedly returned: %v", err)
	}()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	restored, _ := open()
	report, err := restored.Refresh()
	if err != nil || report.Books != 2 || report.Opened != 1 || report.OpenReasons["unindexed"] != 1 {
		t.Fatalf("resume should only open the second volume: %+v, %v", report, err)
	}
	if book, ok := restored.Lookup(firstID); !ok || book.Source != "01.cbz" {
		t.Fatalf("first volume identity changed: %+v", book)
	}
}

const testLibrary = "A0000001"
const testOtherLibrary = "B0000002"

func TestScanObservedIO(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "1.cbz")
	lib, books := pendingDigests(t, root)
	var metadata, read int
	lib.Scanner.ObserveIO = func(_ time.Duration, n int) {
		if n == 0 {
			metadata++
		}
		read += n
	}
	if err := lib.BackfillDigests(context.Background()); err != nil || int64(read) != books[0].Bytes {
		t.Fatal("digest did not read the archive exactly once", read, err)
	}
	for _, event := range []bool{false, true} {
		metadata, read = 0, 0
		var err error
		if event {
			_, err = lib.ScanChanges(context.Background(), books[0].LibraryID, nil, []string{"1.cbz"})
		} else {
			_, err = lib.Refresh()
		}
		if err != nil || metadata == 0 || read != 0 {
			t.Fatal("unchanged archive", event, metadata, read, err)
		}
	}
	fixture(t, root, "2.cbz")
	if _, err := lib.Refresh(); err != nil || int64(read) != books[0].Bytes {
		t.Fatal("new small ZIP should share a single read for parsing and hashing", read, err)
	}
}
