package main

import (
	"database/sql"
	"fmt"

	"mangagopher/internal/access"
	"mangagopher/internal/catalog"
)

func openAccounts(db *sql.DB, path string) (*access.Accounts, func(), error) {
	var journal string
	if err := db.QueryRow("PRAGMA journal_mode=WAL").Scan(&journal); err != nil {
		return nil, nil, err
	}
	if journal != "wal" {
		return nil, nil, fmt.Errorf("SQLite returned journal mode %q, expected WAL", journal)
	}
	reads, err := catalog.OpenReadOnlyDatabase(path)
	if err != nil {
		return nil, nil, err
	}
	reads.SetMaxOpenConns(4)
	accounts, err := access.NewWithCredentialReader(db, reads)
	if err != nil {
		reads.Close()
		return nil, nil, err
	}
	if err := reads.Ping(); err != nil {
		reads.Close()
		return nil, nil, err
	}
	return accounts, func() { reads.Close() }, nil
}
