package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/scan"
)

func scheduledLibrary(t *testing.T) (*libraryWatch, *catalog.Library, *sql.DB) {
	t.Helper()
	root := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	lib, err := catalog.Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := lib.Sources()
	if err != nil {
		t.Fatal(err)
	}
	return &libraryWatch{source: sources[0]}, lib, db
}

func writeTestVolumes(t *testing.T, root string, names ...string) {
	t.Helper()
	data, err := os.ReadFile("../../internal/archive/testdata/panels.epub")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLiveScansLeaveNoDuplicateScheduledWork(t *testing.T) {
	w, lib, db := scheduledLibrary(t)
	if !scan.ReliableNotifications(w.source.Path) {
		t.Skip("unreliable mounts must always reconcile at a deadline")
	}
	jobs, err := scan.NewJobs(db, db, lib.ScanLibraryWithProgress)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	w.fallback = true
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.observe(ctx, lib, jobs, true)
	}()
	defer func() { cancel(); <-done; jobs.Wait() }()
	afterLive := func(count int) {
		t.Helper()
		for {
			if ctx.Err() != nil {
				t.Fatal("timed out waiting for live scan", count)
			}
			h, _, err := jobs.History(ctx, scan.HistoryWindow{})
			if err != nil {
				t.Fatal(err)
			}
			if len(h) == count && h[0].State == "done" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		jobs.Wait()
		if !w.submit(ctx, lib, jobs) {
			t.Fatal("scheduled submission unexpectedly busy")
		}
		jobs.Wait()
		if h, _, err := jobs.History(ctx, scan.HistoryWindow{}); err != nil || len(h) != count {
			t.Fatalf("deadline repeated a live scan; got %d jobs, want %d: %v", len(h), count, err)
		}
	}
	afterLive(1)
	writeTestVolumes(t, w.source.Path, "one.epub")
	afterLive(2)
	if len(lib.List()) != 1 {
		t.Fatal("live event did not publish a volume")
	}
}

func TestLiveScanReportsRejectedRegistration(t *testing.T) {
	w, lib, db := scheduledLibrary(t)
	jobs, err := scan.NewJobs(db, db, lib.ScanLibraryWithProgress)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TRIGGER reject BEFORE INSERT ON scan_jobs BEGIN SELECT RAISE(ABORT, 'secret detail'); END"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	stop := obs.Start(&out, "info")
	err = w.start(lib, jobs, []string{"private.epub"}, false)
	stop()
	if err == nil || !bytes.Contains(out.Bytes(), []byte(`"msg":"scan.watch"`)) ||
		!bytes.Contains(out.Bytes(), []byte(`"stage":"submit"`)) ||
		bytes.Contains(out.Bytes(), []byte("secret detail")) || bytes.Contains(out.Bytes(), []byte("private.epub")) {
		t.Fatal("live submission failure was missing or included private details")
	}
}

func TestLiveScanRetriesOnlyUnresolvedWorkAtDeadline(t *testing.T) {
	ctx := context.Background()
	w, lib, db := scheduledLibrary(t)
	writeTestVolumes(t, w.source.Path, "retry.epub", "other.epub")
	var baselines int
	jobs, err := scan.NewJobs(db, db, func(_ context.Context, _ string, _ bool, _ func(scan.Progress), _ ...string) (scan.Report, error) {
		baselines++
		switch baselines {
		case 1:
			return scan.Report{RetryPaths: []string{"retry.epub"}, Errors: []string{"unstable archive"}}, nil
		case 2:
			return scan.Report{WalkFailed: true, Errors: []string{"unreadable directory"}}, nil
		default:
			return scan.Report{Errors: []string{"permanent archive warning"}}, nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	live := func(name string) {
		t.Helper()
		w.mu.Lock()
		err := w.start(lib, jobs, []string{name}, false)
		w.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		jobs.Wait()
	}
	deadline := func() {
		t.Helper()
		if !w.submit(ctx, lib, jobs) {
			t.Fatal("unexpected busy job")
		}
		jobs.Wait()
	}
	live(".")
	deadline()
	if books := lib.List(); baselines != 1 || len(books) != 1 || books[0].Source != "retry.epub" {
		t.Fatalf("failed file retry: %d baselines, %d books", baselines, len(books))
	}
	live(".")
	deadline()
	deadline()
	if _, total, err := jobs.History(ctx, scan.HistoryWindow{}); err != nil || baselines != 3 || total != 4 {
		t.Fatalf("want one more baseline for walk failure, no retry for archive warning: %d baselines, %d jobs, %v", baselines, total, err)
	}

	// An old baseline retry is also covered if a later live job has
	// to reconcile after its directory was replaced by a symlink.
	w.mark(".")
	if err := os.Symlink(t.TempDir(), filepath.Join(w.source.Path, "replaced")); err != nil {
		t.Skipf("symlinks not supported: %v", err)
	}
	live("replaced/one.epub")
	deadline()
	if _, total, err := jobs.History(ctx, scan.HistoryWindow{}); err != nil || baselines != 4 || total != 5 {
		t.Fatalf("live fallback did not clear the older baseline: %d baselines, %d jobs, %v", baselines, total, err)
	}
}

func TestScheduledScanPublishesNewVolume(t *testing.T) {
	w, lib, db := scheduledLibrary(t)
	if err := lib.SetScanSchedule(scan.Plan{Mode: "interval", Minutes: 60}); err != nil {
		t.Fatal(err)
	}
	jobs, err := scan.NewJobs(db, db, lib.ScanLibraryWithProgress)
	if err != nil {
		t.Fatal(err)
	}
	writeTestVolumes(t, w.source.Path, "New.epub")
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
	if err != nil || len(history) != 1 || history[0].State != "done" || history[0].LibraryID != w.source.ID {
		t.Fatalf("history: %+v, %v", history, err)
	}
}

func TestScheduledWarningAndBusyPreserveOnlyPendingChanges(t *testing.T) {
	ctx := context.Background()
	w, lib, db := scheduledLibrary(t)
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
	w.mark(".")
	if err := os.WriteFile(filepath.Join(w.source.Path, "bad.cbz"), []byte("bad zip"), 0600); err != nil {
		t.Fatal(err)
	}
	if !w.submit(ctx, lib, jobs) || history(1).State != "warning" {
		t.Fatal("missing archive warning")
	}
	if !w.submit(ctx, lib, jobs) {
		t.Fatal("idle library still busy")
	}
	history(1)

	writeTestVolumes(t, w.source.Path, "new.epub")
	hold := make(chan struct{})
	_, err = jobs.StartChanges(scopeFor(w.source), scan.ChangeJob{Scheduled: true, Run: func(context.Context, func(scan.Progress)) (scan.Report, error) {
		<-hold
		return scan.Report{}, nil
	}})
	if err != nil {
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
	writeTestVolumes(t, w.source.Path, "later.epub")
	if !w.submit(ctx, lib, jobs) || history(4).Report.Opened != 1 || len(lib.List()) != 2 {
		t.Fatal("events after submission lost")
	}
}
