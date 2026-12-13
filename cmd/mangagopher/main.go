package main

import (
	"context"
	"flag"
	"log"
	"mangagopher/internal/catalog"
	"mangagopher/internal/httpapi"
	"mangagopher/internal/reader"
	"mangagopher/internal/scan"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	dir := flag.String("library", ".local/library", "local CBZ directory")
	addr := flag.String("listen", "127.0.0.1:18082", "HTTP listen address")
	state := flag.String("database", ".local/catalog.sqlite", "SQLite application database")
	watch := flag.Bool("watch-library", false, "scan library directories after filesystem changes")
	flag.Parse()
	if _, err := os.Stat("web/dist/index.html"); err != nil {
		log.Printf("无法读取前端首页：%v。从仓库根目录运行 npm --prefix web run build，再启动服务。", err)
	}
	if err := os.MkdirAll(filepath.Dir(*state), 0700); err != nil {
		log.Fatal(err)
	}
	tags, err := catalog.OpenTags(*state)
	if err != nil {
		log.Fatal(err)
	}
	defer tags.Close()
	db, err := catalog.OpenDatabase(*state)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	accounts, closeCredentialReads, err := openAccounts(db, *state)
	if err != nil {
		log.Fatal(err)
	}
	defer closeCredentialReads()
	progress, err := reader.New(db)
	if err != nil {
		log.Fatal(err)
	}
	covers, err := reader.NewCovers(db)
	if err != nil {
		log.Fatal(err)
	}
	lists, err := catalog.NewReadLists(db)
	if err != nil {
		log.Fatal(err)
	}
	collections, err := catalog.NewCollections(db)
	if err != nil {
		log.Fatal(err)
	}
	started := time.Now()
	lib, err := catalog.Open(*dir, db)
	if err != nil {
		log.Fatal(err)
	}
	if err := tags.EnableShelfRevisions(); err != nil {
		log.Fatal(err)
	}
	jobs, err := scan.NewJobs(db, lib.ScanLibraryWithProgress, map[scan.Kind]func(string) (scan.Report, error){scan.DeepScan: lib.DeepScanLibrary, scan.Metadata: lib.RefreshLibraryMetadata, scan.Analysis: lib.AnalyzeLibrary})
	if err != nil {
		log.Fatal(err)
	}
	snapshotReady, err := lib.StartupSnapshotReady()
	if err != nil {
		log.Fatal(err)
	}
	if snapshotReady {
		if _, err := jobs.Start(scan.Scope{}, false); err != nil {
			log.Fatal(err)
		}
	} else {
		report, err := lib.Refresh()
		if err != nil {
			log.Fatal(err)
		}
		if err := jobs.RecordStartup(started, report); err != nil {
			log.Fatal(err)
		}
		for _, warning := range report.Errors {
			log.Printf("scan: %s", warning)
		}
	}
	log.Printf("http://%s", *addr)
	app := httpapi.Handler(lib, tags, accounts, progress, lists, collections, jobs, covers)
	server := &http.Server{Addr: *addr, Handler: withStatus(app, db)}
	stopping, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	served := make(chan error, 1)
	go func() { served <- server.ListenAndServe() }()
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
	recommendationsDone := make(chan struct{})
	go func() {
		defer close(recommendationsDone)
		select {
		case <-startupDone:
		case <-stopping.Done():
			return
		}
		tags.RunRecommendations(stopping, lib, func(err error) {
			log.Printf("推荐索引: %v", err)
		})
	}()
	backfilled := make(chan struct{})
	go func() {
		defer close(backfilled)
		jobs.Wait()
		close(startupDone)
		if err := lib.BackfillDigests(stopping); err != nil && stopping.Err() == nil {
			log.Printf("卷册摘要: %v", err)
		}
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
				log.Printf("监视书库 %s: %v", source.Name, err)
			}
		})
	}()

	select {
	case err := <-served:
		log.Fatal(err)
	case <-stopping.Done():
		stop()
		if err := server.Shutdown(context.Background()); err != nil {
			log.Printf("HTTP shutdown: %v", err)
		}
		<-schedulerDone
		<-watcherDone
		jobs.Wait()
		<-backfilled
		<-coversDone
		<-recommendationsDone
	}
}

func warmCovers(ctx context.Context, lib *catalog.Library, covers *reader.Covers) {
	changes := lib.FileChanges()
	for {
		select {
		case <-ctx.Done():
			return
		case ids := <-changes:
			var failed int
			var firstErr error
			for id := range ids {
				if ctx.Err() != nil {
					return
				}
				b, ok := lib.Lookup(id)
				if !ok || b.Pages == 0 {
					continue
				}
				if err := covers.WarmCover(ctx, b.ID, b.Path, b.FileVersion(), b.Pages); err != nil {
					if failed == 0 {
						firstErr = err
					}
					failed++
				}
			}
			if failed > 0 && ctx.Err() == nil {
				log.Printf("未能生成 %d 张封面，首个错误为 %v", failed, firstErr)
			}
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
			log.Printf("读取扫描计划: %v", err)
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
					log.Printf("提交定时扫描: %v", err)
				}
				return err == nil
			})
		}
	}
}
