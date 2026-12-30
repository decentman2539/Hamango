package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"hamango/internal/catalog"
	"hamango/internal/httpapi"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
	"hamango/internal/scan"
	"hamango/internal/update"
)

func main() {
	stopLogs := obs.Start(os.Stderr, os.Getenv("HAMANGO_LOG_LEVEL"))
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
	if control := os.Getenv("HAMANGO_UPDATE_DIR"); control != "" && (!filepath.IsAbs(control) || !filepath.IsAbs(*dir) || !filepath.IsAbs(*state)) {
		return failed("update_paths", errors.New("guarded updates require absolute control, library and database paths"))
	}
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
	stopActivity, err := obs.StartActivity(db, reads)
	if err != nil {
		return failed("activity", err)
	}
	defer stopActivity()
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
	lib.Scanner.Limit = covers.ScanLimit
	lib.Scanner.ObserveIO = covers.ObserveIO
	lib.BackgroundLimit = covers.BackgroundLimit
	lib.AcquireBackgroundRead = covers.AcquireBackgroundRead
	lib.BeginScan = covers.BeginScan
	covers.BindCoverSource(lib.CoverSource)
	if err := tags.EnableShelfRevisions(); err != nil {
		return failed("revisions", err)
	}
	jobs, err := scan.NewJobs(db, reads, lib.ScanLibraryWithProgress, map[scan.Kind]func(context.Context, string) (scan.Report, error){scan.DeepScan: lib.DeepScanLibrary, scan.Metadata: lib.RefreshLibraryMetadata, scan.Analysis: lib.AnalyzeLibrary})
	if err != nil {
		return failed("scan_jobs", err)
	}
	snapshotReady, err := lib.StartupSnapshotReady()
	if err != nil {
		return failed("snapshot", err)
	}
	var report scan.Report
	if !snapshotReady {
		report, err = lib.Refresh()
		if err != nil {
			return failed("scan_refresh", err)
		}
	}
	lib.ConfigureImageSearch(*state+".search", jobs)
	// Subscribe before starting the scan. A new catalog can warm each batch
	// immediately; restored books must first be checked for replacements.
	changes := lib.FileChanges()
	restored := len(changes) != 0
	if snapshotReady {
		if _, err := jobs.Start(scan.Scope{Kind: scan.Full}, false); err != nil {
			return failed("scan_start", err)
		}
	} else {
		if err := jobs.RecordStartup(started, report); err != nil {
			return failed("scan_record", err)
		}
	}
	app := httpapi.Handler(lib, tags, accounts, progress, lists, collections, jobs, covers)
	server := &http.Server{Addr: *addr, Handler: obs.HTTP(update.Guarded(withStatus(app, reads), *state)), ErrorLog: obs.ServerLog()}
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return failed("listen", err)
	}
	stopping, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go obs.TrackProcess(stopping, reads, db)
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	obs.Event(context.Background(), "service.start", boot, nil,
		slog.String("version", version), slog.String("revision", revision), slog.Bool("snapshot", snapshotReady),
		slog.Bool("watch", *watch), slog.Bool("debug", obs.Debug()))
	startupDone := make(chan struct{})
	coversDone := make(chan struct{})
	go func() {
		defer close(coversDone)
		if restored {
			select {
			case <-startupDone:
			case <-stopping.Done():
				return
			}
		}
		warmCovers(stopping, lib, covers, changes)
	}()
	indexesDone := make(chan struct{})
	preview := func(b catalog.Book, stamp string) catalog.WorkPreviews {
		return covers.IndexPreviews(b.ID, b.Path, b.CoverVersion(b.FileVersion()), stamp)
	}
	searchDone := make(chan struct{})
	go func() {
		defer close(searchDone)
		select {
		case <-startupDone:
			lib.RunImageSearch(stopping, preview)
		case <-stopping.Done():
		}
	}()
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
			tags.RunWorkMatching(stopping, lib, preview)
		}()
		tags.RunIndexes(stopping, lib, nil)
		<-matchesDone
	}()
	backfilled := make(chan struct{})
	go func() {
		defer close(backfilled)
		jobs.Wait()
		close(startupDone)
		lib.RunDigests(stopping)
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
		runScanSchedule(stopping, lib, jobs, ticker.C, *watch)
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
		jobs.Wait()
		<-backfilled
		<-coversDone
		<-indexesDone
		<-searchDone
	}
	obs.Event(stopping, "service.stop", boot, nil)
	return 0
}

func warmCovers(ctx context.Context, lib *catalog.Library, covers *reader.Covers, changes <-chan map[string]struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case ids := <-changes:
			covers.WarmBatch(ctx, ids, lib.AcquireBackgroundBook)
		}
	}
}
