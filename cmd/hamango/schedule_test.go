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
	if err := lib.SetScanSchedule(scan.Plan{Mode: "interval", Minutes: 60}); err != nil {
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
	runScanSchedule(context.Background(), lib, jobs, ticks, false)
	jobs.Wait()
	if len(lib.List()) != 1 {
		t.Fatalf("scheduled scan published %d books", len(lib.List()))
	}
	history, _, err := jobs.History(context.Background(), scan.HistoryWindow{})
	if err != nil || len(history) != 1 || history[0].State != "done" || history[0].LibraryID != sources[0].ID {
		t.Fatalf("history: %+v, %v", history, err)
	}
}

func TestScheduledWarningAndBusyPreserveOnlyPendingChanges(t *testing.T) {
	ctx := context.Background()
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
	jobs, err := scan.NewJobs(db, db, lib.ScanLibraryWithProgress)
	if err != nil {
		t.Fatal(err)
	}
	history := func(count int) scan.Job {
		t.Helper()
		jobs.Wait()
		h, _, err := jobs.History(ctx, scan.HistoryWindow{})
		if err != nil || len(h) != count {
			t.Fatalf("got %d jobs, want %d: %v", len(h), count, err)
		}
		return h[0]
	}
	w := &libraryWatch{source: sources[0]}
	w.mark(".")
	if err := os.WriteFile(filepath.Join(root, "bad.cbz"), []byte("bad zip"), 0600); err != nil {
		t.Fatal(err)
	}
	if !w.submit(ctx, lib, jobs) || history(1).State != "warning" {
		t.Fatal("missing archive warning")
	}
	if !w.submit(ctx, lib, jobs) {
		t.Fatal("idle library still busy")
	}
	history(1)

	hold := make(chan struct{})
	_, err = jobs.StartChanges(scopeFor(w.source), true, func(func(scan.Progress)) (scan.Report, error) {
		<-hold
		return scan.Report{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../internal/archive/testdata/panels.epub")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "new.epub"), data, 0600); err != nil {
		t.Fatal(err)
	}
	w.mark("new.epub")
	accepted := w.submit(ctx, lib, jobs)
	close(hold)
	history(2)
	if accepted || !w.submit(ctx, lib, jobs) {
		t.Fatal("busy submission lost or consumed")
	}
	w.mark("later.epub")
	if h := history(3); h.State != "done" || h.Report.Opened != 1 || h.Report.Directories != 0 {
		t.Fatal(h)
	}
	if err := os.WriteFile(filepath.Join(root, "later.epub"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if !w.submit(ctx, lib, jobs) || history(4).Report.Opened != 1 || len(lib.List()) != 2 {
		t.Fatal("events after submission lost")
	}
}
