package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hamango/internal/catalog"
	"hamango/internal/scan"
)

func TestScheduledScanPublishesNewVolume(t *testing.T) {
	root := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := catalog.Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := lib.Sources()
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.SetLibraryScanHours(sources[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	jobs, err := scan.NewJobs(db, db, lib.ScanLibraryWithProgress)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../internal/archive/testdata/panels.epub")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "New.epub"), data, 0600); err != nil {
		t.Fatal(err)
	}
	ticks := make(chan time.Time, 2)
	now := time.Unix(0, 0)
	ticks <- now
	ticks <- now.Add(time.Hour)
	close(ticks)
	runScanSchedule(context.Background(), lib, jobs, ticks)
	jobs.Wait()
	if len(lib.List()) != 1 {
		t.Fatalf("scheduled scan published %d books", len(lib.List()))
	}
	history, _, err := jobs.History(context.Background(), scan.HistoryWindow{})
	if err != nil || len(history) != 1 || history[0].State != "done" || history[0].LibraryID != sources[0].ID {
		t.Fatalf("history: %+v, %v", history, err)
	}
}
