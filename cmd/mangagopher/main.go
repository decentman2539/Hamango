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
	jobs, err := scan.NewJobs(db, lib.ScanLibraryWithProgress, map[scan.Kind]func(int64) (scan.Report, error){scan.DeepScan: lib.DeepScanLibrary, scan.Metadata: lib.RefreshLibraryMetadata, scan.Analysis: lib.AnalyzeLibrary})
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
	backfilled := make(chan struct{})
	go func() {
		defer close(backfilled)
		jobs.Wait()
		if err := lib.BackfillDigests(stopping); err != nil && stopping.Err() == nil {
			log.Printf("卷册摘要: %v", err)
		}
	}()
	select {
	case err := <-served:
		log.Fatal(err)
	case <-stopping.Done():
		stop()
		if err := server.Shutdown(context.Background()); err != nil {
			log.Printf("HTTP shutdown: %v", err)
		}
		jobs.Wait()
		<-backfilled
	}
}
