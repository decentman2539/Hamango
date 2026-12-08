package main

import (
	"database/sql"
	"flag"
	"log"
	"mangagopher/internal/access"
	"mangagopher/internal/catalog"
	"mangagopher/internal/httpapi"
	"mangagopher/internal/reader"
	"mangagopher/internal/scan"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func main() {
	dir := flag.String("library", ".local/library", "local CBZ directory")
	addr := flag.String("listen", "127.0.0.1:18082", "HTTP listen address")
	state := flag.String("database", ".local/catalog.sqlite", "SQLite application database")
	flag.Parse()
	if err := os.MkdirAll(filepath.Dir(*state), 0700); err != nil {
		log.Fatal(err)
	}
	tags, err := catalog.OpenTags(*state)
	if err != nil {
		log.Fatal(err)
	}
	defer tags.Close()
	db, err := sql.Open("sqlite3", *state)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	accounts, err := access.New(db)
	if err != nil {
		log.Fatal(err)
	}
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
	lib, report, err := catalog.LoadWithReport(*dir, db)
	if err != nil {
		log.Fatal(err)
	}
	if err := tags.EnableShelfRevisions(); err != nil {
		log.Fatal(err)
	}
	jobs, err := scan.NewJobs(db, lib.Refresh)
	if err != nil {
		log.Fatal(err)
	}
	if err := jobs.RecordStartup(started, report); err != nil {
		log.Fatal(err)
	}
	for _, warning := range report.Errors {
		log.Printf("scan: %s", warning)
	}
	log.Printf("%d books, opened %d archives, http://%s", report.Books, report.Opened, *addr)
	app := httpapi.Handler(lib, tags, accounts, progress, lists, collections, jobs, covers)
	log.Fatal(http.ListenAndServe(*addr, withStatus(app, db)))
}
