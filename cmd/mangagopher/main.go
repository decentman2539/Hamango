package main

import (
	"context"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"mangagopher/internal/catalog"
	"mangagopher/internal/httpapi"
	obs "mangagopher/internal/observability"
	"mangagopher/internal/reader"
	"mangagopher/internal/scan"
)

func main() {
	stopLogs := obs.Start(os.Stderr, os.Getenv("MG_LOG_LEVEL"))
	code := run()
	stopLogs()
	if code != 0 {
		os.Exit(code)
	}
}

func run() int {
	boot := time.Now()
	failed := func(stage string, err error) int {
		obs.Event(context.Background(), "service.startup", boot, err, slog.String("stage", stage), slog.String("version", version))
		return 1
	}
	dir := flag.String("library", ".local/library", "local CBZ directory")
	addr := flag.String("listen", "127.0.0.1:18082", "HTTP listen address")
	state := flag.String("database", ".local/catalog.sqlite", "SQLite application database")
	watch := flag.Bool("watch-library", false, "scan library directories after filesystem changes")
	flag.Parse()
	if _, err := os.Stat("web/dist/index.html"); err != nil {
		obs.Event(context.Background(), "service.web_assets", boot, err)
	}
	if err := os.MkdirAll(filepath.Dir(*state), 0700); err != nil {
		return failed("state_directory", err)
	}
	db, err := catalog.OpenDatabase(*state)
	if err != nil {
		return failed("database", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	accounts, reads, err := openAccounts(db, *state)
	if err != nil {
		return failed("accounts", err)
	}
	defer reads.Close()
	tags, err := catalog.OpenTagsWithReader(*state, reads)
	if err != nil {
		return failed("tags", err)
	}
	defer tags.Close()
	progress, err := reader.NewWithReader(db, reads)
	if err != nil {
		return failed("progress", err)
	}
	covers, err := reader.NewCoversWithReader(db, reads)
	if err != nil {
		return failed("covers", err)
	}
	defer covers.Close()
	lists, err := catalog.NewReadLists(db)
	if err != nil {
		return failed("read_lists", err)
	}
	collections, err := catalog.NewCollections(db)
	if err != nil {
		return failed("collections", err)
	}
	started := time.Now()
	lib, err := catalog.OpenWithReader(*dir, db, reads)
	if err != nil {
		return failed("catalog", err)
	}
	covers.BindCoverSource(func(id string) (string, string) {
		book, ok := lib.Lookup(id)
		if !ok {
			return "", ""
		}
		return book.Path, book.FileVersion()
	})
	if err := tags.EnableShelfRevisions(); err != nil {
		return failed("revisions", err)
	}
	jobs, err := scan.NewJobs(db, reads, lib.ScanLibraryWithProgress, map[scan.Kind]func(string) (scan.Report, error){scan.DeepScan: lib.DeepScanLibrary, scan.Metadata: lib.RefreshLibraryMetadata, scan.Analysis: lib.AnalyzeLibrary})
	if err != nil {
		return failed("scan_jobs", err)
	}
	snapshotReady, err := lib.StartupSnapshotReady()
	if err != nil {
		return failed("snapshot", err)
	}
	if snapshotReady {
		if _, err := jobs.Start(scan.Scope{}, false); err != nil {
			return failed("scan_start", err)
		}
	} else {
		report, err := lib.Refresh()
		if err != nil {
			return failed("scan_refresh", err)
		}
		if err := jobs.RecordStartup(started, report); err != nil {
			return failed("scan_record", err)
		}
	}
	app := httpapi.Handler(lib, tags, accounts, progress, lists, collections, jobs, covers)
	server := &http.Server{Addr: *addr, Handler: obs.HTTP(withStatus(app, reads)), ErrorLog: obs.ServerLog()}
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return failed("listen", err)
	}
	stopping, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	obs.Event(context.Background(), "service.start", boot, nil,
		slog.String("version", version), slog.String("revision", revision), slog.Bool("snapshot", snapshotReady),
		slog.Bool("watch", *watch), slog.Bool("debug", obs.Debug()))
	startupDone := make(chan struct{})
	coversDone := make(chan struct{})
	go func() {
		defer close(coversDone)
		select {
		case <-startupDone:
		case <-stopping.Done():
			return
		}
		warmCovers(stopping, lib, covers)
	}()
	indexesDone := make(chan struct{})
	go func() {
		defer close(indexesDone)
		// Warm the restored catalog while the filesystem scan runs. Wait
		// for its final snapshot before starting any image sampling.
		matchesDone := make(chan struct{})
		go func() {
			defer close(matchesDone)
			select {
			case <-startupDone:
			case <-stopping.Done():
				return
			}
			tags.RunWorkMatching(stopping, lib, func(b catalog.Book, stamp string) catalog.WorkPreviews {
				return covers.IndexPreviews(b.ID, b.Path, b.FileVersion(), stamp)
			})
		}()
		tags.RunIndexes(stopping, lib, nil)
		<-matchesDone
	}()
	backfilled := make(chan struct{})
	go func() {
		defer close(backfilled)
		jobs.Wait()
		close(startupDone)
		lib.BackfillDigests(stopping)
	}()
	schedulerDone := make(chan struct{})
	go func() {
		defer close(schedulerDone)
		select {
		case <-startupDone:
		case <-stopping.Done():
			return
		}
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		runScanSchedule(stopping, lib, jobs, ticker.C)
	}()
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		if !*watch {
			return
		}
		select {
		case <-startupDone:
		case <-stopping.Done():
			return
		}
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		watchSources(stopping, ticker.C, lib.Sources, func(ctx context.Context, source catalog.Source, reconcile bool) {
			scope := scan.Scope{LibraryID: source.ID, LibraryName: source.Name}
			watchStart := time.Now()
			err := scan.WatchDirectory(ctx, source.Path, reconcile, func(dirs []string) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				if len(dirs) == 1 && dirs[0] == "." {
					_, err := jobs.StartReconcile(scope)
					return err
				}
				_, err := jobs.StartDirectories(scope, func() (scan.Report, error) { return lib.ScanDirectories(source.ID, dirs) })
				return err
			})
			if err != nil {
				obs.Event(ctx, "scan.watch", watchStart, err, slog.String("library_id", source.ID))
			}
		})
	}()

	select {
	case err := <-served:
		return failed("serve", err)
	case <-stopping.Done():
		stop()
		if err := server.Shutdown(context.Background()); err != nil {
			obs.Event(stopping, "service.shutdown", time.Now(), err)
		}
		<-schedulerDone
		<-watcherDone
		jobs.Wait()
		<-backfilled
		<-coversDone
		<-indexesDone
	}
	obs.Event(stopping, "service.stop", boot, nil)
	return 0
}

func warmCovers(ctx context.Context, lib *catalog.Library, covers *reader.Covers) {
	changes := lib.FileChanges()
	for {
		select {
		case <-ctx.Done():
			return
		case ids := <-changes:
			covers.WarmBatch(ctx, ids, func(id string) (string, string, int) {
				b, ok := lib.Lookup(id)
				if !ok {
					return "", "", 0
				}
				return b.Path, b.FileVersion(), b.Pages
			})
		}
	}
}

func runScanSchedule(ctx context.Context, lib *catalog.Library, jobs *scan.Jobs, ticks <-chan time.Time) {
	var schedule scan.Schedule
	for ctx.Err() == nil {
		var now time.Time
		select {
		case tick, ok := <-ticks:
			if !ok {
				return
			}
			now = tick
		case <-ctx.Done():
			return
		}
		sources, err := lib.Sources()
		if err != nil {
			obs.Event(ctx, "scan.schedule_read", time.Now(), err)
		} else {
			targets := make([]scan.ScheduledLibrary, 0, len(sources))
			for _, source := range sources {
				targets = append(targets, scan.ScheduledLibrary{Scope: scan.Scope{LibraryID: source.ID, LibraryName: source.Name}, Interval: time.Duration(source.ScanHours) * time.Hour})
			}
			schedule.Check(now, targets, func(scope scan.Scope) bool {
				if ctx.Err() != nil {
					return false
				}
				_, err := jobs.Start(scope, false)
				if err != nil && err != scan.ErrBusy {
					obs.Event(ctx, "scan.schedule_start", time.Now(), err, slog.String("library_id", scope.LibraryID))
				}
				return err == nil
			})
		}
	}
}
