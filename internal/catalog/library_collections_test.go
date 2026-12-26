package catalog

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"hamango/internal/scan"
)

func TestLibraryCollectionsMigration(t *testing.T) {
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "before.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	if _, err := db.Exec(`CREATE TABLE library_roots(id TEXT PRIMARY KEY,name TEXT UNIQUE,path TEXT UNIQUE,
        scan_hours INTEGER NOT NULL DEFAULT 0 CHECK(scan_hours IN (0,1,24,168)),is_primary INTEGER) WITHOUT ROWID;
        INSERT INTO library_roots VALUES ('A1234567','Old',?,24,1),('B1234567','Disabled',?,0,0),
        ('C1234567','Hourly',?,1,0),('D1234567','Weekly',?,168,0)`, root, t.TempDir(), t.TempDir(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		lib, err := Open(root, db)
		if err != nil {
			t.Fatal(err)
		}
		sources, err := lib.Sources()
		if err != nil || len(sources) != 4 {
			t.Fatal(sources, err)
		}
		for _, s := range sources {
			if !s.AutoCollections {
				t.Fatalf("existing library settings changed: %+v", s)
			}
		}
		checkGlobalDefault(t, lib)
	}
}

func TestLibraryPerRootScheduleRemoved(t *testing.T) {
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "before.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	if _, err := db.Exec(`CREATE TABLE library_roots(id TEXT PRIMARY KEY,name TEXT UNIQUE,path TEXT UNIQUE,
 scan_schedule TEXT NOT NULL DEFAULT '{"mode":"off"}' CHECK(json_valid(scan_schedule)),
 auto_collections INTEGER NOT NULL DEFAULT 0, is_primary INTEGER) WITHOUT ROWID;
 INSERT INTO library_roots VALUES ('A1234567','Old',?,'{"mode":"daily","time":"08:30"}',0,1)`, root); err != nil {
		t.Fatal(err)
	}
	lib, err := Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	checkGlobalDefault(t, lib)
	sources, err := lib.Sources()
	if err != nil || len(sources) != 1 || sources[0].AutoCollections {
		t.Fatal(sources, err)
	}
}

func checkGlobalDefault(t *testing.T, lib *Library) {
	t.Helper()
	want := scan.Plan{Mode: "weekly", Time: "03:00", Weekdays: scan.Weekdays{7}}
	if got, err := lib.ScanSchedule(); err != nil || got != want {
		t.Fatalf("global default: %+v, %v", got, err)
	}
	var cols int
	if err := lib.db.QueryRow("SELECT count(*) FROM pragma_table_info('library_roots') WHERE name IN ('scan_hours','scan_schedule')").Scan(&cols); err != nil || cols != 0 {
		t.Fatalf("stale schedule columns: %d, %v", cols, err)
	}
}

func TestWorkLibraryParticipation(t *testing.T) {
	s, lib, root, first, _ := recommendationFixture(t)
	for i := range 6 {
		workFixture(t, root, fmt.Sprintf("Other %d.cbz", i))
	}
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	workFixture(t, dir, "Forest 2.cbz")
	extra, err := lib.AddLibrary("gallery", dir, false)
	if err != nil || extra.AutoCollections {
		t.Fatal(extra, err)
	}
	var second string
	for _, b := range lib.List() {
		if b.LibraryID == extra.ID {
			second = b.ID
		}
	}
	if second == "" {
		t.Fatal("excluded book missing from shelf")
	}
	for _, id := range []string{first, second} {
		if err := s.Replace(id, []string{"艺术家:Oak"}); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	all := func(string) bool { return true }
	runIndex(t, s, lib, nil)
	idx := &s.recommendations
	check := func(want bool) {
		t.Helper()
		awaitIndex(t, func() bool {
			idx.mu.RLock()
			defer idx.mu.RUnlock()
			b := idx.books[second]
			return b != nil && (b.workID != "") == want
		})
		_, groups, candidates := idx.workCandidates()
		if (candidates[second] != nil) != want {
			t.Fatal("wrong sample set")
		}
		for _, group := range groups {
			for _, b := range group {
				if b.id == second && !want {
					t.Fatal("excluded creator can still link titles")
				}
			}
		}
		_, n, err := s.WorkSeriesPage(ctx, lib, all, CollectionFilter{Query: "Forest"}, 0, 24)
		if err != nil || (n == 1) != want {
			t.Fatalf("Forest collections=%d want enabled=%v: %v", n, want, err)
		}
		rec, err := s.Recommendations(ctx, lib, second, 1, all, 8)
		if err != nil || len(rec) != 1 || rec[0].ID != first || (rec[0].Reason == "series") != want {
			t.Fatal(rec, err)
		}
	}
	check(false)
	set := func(id string, enabled bool) {
		t.Helper()
		source, err := lib.UpdateLibrary(id, LibraryPatch{AutoCollections: &enabled})
		if err != nil || source.AutoCollections != enabled {
			t.Fatal(source, err)
		}
	}
	set(extra.ID, true)
	check(true)
	set(extra.ID, false)
	check(false)
	before := s.WorkVersion()
	set(extra.ID, false)
	name := "renamed"
	if source, err := lib.UpdateLibrary(extra.ID, LibraryPatch{Name: &name}); err != nil || source.AutoCollections {
		t.Fatal(source, err)
	}
	if err := s.WarmRecommendations(ctx, lib); err != nil || s.WorkVersion() != before {
		t.Fatal("unnecessary work rebuild", err)
	}
	title := "Different 01"
	if _, err := lib.PatchMetadata(second, map[string]*string{"title": &title}); err != nil {
		t.Fatal(err)
	}
	if err := s.WarmRecommendations(ctx, lib); err != nil || s.WorkVersion() != before {
		t.Fatal("excluded book edit restarted matching", err)
	}
	s.SetManualSeries([]ManualSeries{{ID: "custom", Books: []string{first, second}}})
	if rec, err := s.Recommendations(ctx, lib, first, 1, all, 8); err != nil || len(rec) != 1 || rec[0].CollectionID != "custom" {
		t.Fatal(rec, err)
	}
	set(lib.primaryID, false)
	awaitIndex(t, func() bool {
		_, _, books := idx.workCandidates()
		return len(books) == 0
	})
	reopened, err := Open(root, s.db)
	if err != nil {
		t.Fatal(err)
	}
	if len(reopened.List()) != 9 {
		t.Fatal("shelf was changed")
	}
	if err := s.WarmRecommendations(ctx, reopened); err != nil {
		t.Fatal(err)
	}
	if err := s.matchWorks(ctx, reopened, func(Book, string) WorkPreviews { panic("sampled excluded book") }, &workCache{}); err != nil {
		t.Fatal(err)
	}
	if _, _, books := idx.workCandidates(); len(books) != 0 {
		t.Fatal("lost exclusions after restart")
	}
}

func TestNewPrimaryDoesNotGroupAutomatically(t *testing.T) {
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(t.TempDir(), db)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := lib.Sources()
	if err != nil || len(sources) != 1 || sources[0].AutoCollections {
		t.Fatal(sources, err)
	}
}
