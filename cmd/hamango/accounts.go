package main

import (
	"database/sql"
	"fmt"
	"runtime"

	"hamango/internal/access"
	"hamango/internal/catalog"
)

func openAccounts(db *sql.DB, path string) (*access.Accounts, *sql.DB, error) {
	var journal string
	if err := db.QueryRow("PRAGMA journal_mode=WAL").Scan(&journal); err != nil {
		return nil, nil, err
	}
	if journal != "wal" {
		return nil, nil, fmt.Errorf("SQLite returned journal mode %q, expected WAL", journal)
	}
	if _, err := db.Exec("PRAGMA synchronous=NORMAL"); err != nil {
		return nil, nil, err
	}
	reads, err := catalog.OpenReadOnlyDatabase(path)
	if err != nil {
		return nil, nil, err
	}
	// Hold enough readers for concurrent metadata, progress and cover requests.
	readers := min(8, max(2, runtime.GOMAXPROCS(0)))
	reads.SetMaxOpenConns(readers)
	reads.SetMaxIdleConns(readers)
	accounts, err := access.NewWithCredentialReader(db, reads)
	if err != nil {
		reads.Close()
		return nil, nil, err
	}
	if err := reads.Ping(); err != nil {
		reads.Close()
		return nil, nil, err
	}
	return accounts, reads, nil
}
