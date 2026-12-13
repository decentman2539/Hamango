package main

import (
	"path/filepath"
	"testing"
	"time"

	"mangagopher/internal/catalog"
)

func TestSessionResolutionDuringDatabaseWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog #1?.sqlite")
	db, err := catalog.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	lib, err := catalog.Open(t.TempDir(), db)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := lib.Sources()
	if err != nil {
		t.Fatal(err)
	}
	accounts, closeReads, err := openAccounts(db, path)
	if err != nil {
		t.Fatal(err)
	}
	defer closeReads()
	const email, password = "reader@example.test", "reader-password"
	if err := accounts.Create(email, password, false); err != nil {
		t.Fatal(err)
	}
	token, err := accounts.Login(email, password)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE users SET download=0 WHERE email=?", email); err != nil {
		t.Fatal(err)
	}
	resolved := make(chan bool, 1)
	go func() {
		user, err := accounts.Resolve(token)
		resolved <- err == nil && user.Email == email && user.Download && user.CanRead(sources[0].ID)
	}()
	select {
	case ok := <-resolved:
		if !ok {
			t.Fatal("session lookup did not see the committed account")
		}
	case <-time.After(time.Second):
		t.Fatal("session lookup waited for the write transaction")
	}
}
