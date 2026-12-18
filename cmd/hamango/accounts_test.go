package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"hamango/internal/catalog"
	"hamango/internal/reader"
	"hamango/internal/scan"
)

func TestRequestReadsDuringDatabaseWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog #1?.sqlite")
	db, err := catalog.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	accounts, reads, err := openAccounts(db, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reads.Close()
	lib, err := catalog.OpenWithReader(t.TempDir(), db, reads)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := lib.Sources()
	if err != nil {
		t.Fatal(err)
	}

	jobs, err := scan.NewJobs(db, reads, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := jobs.RecordStartup(time.Now(), scan.Report{}); err != nil {
		t.Fatal(err)
	}
	handler := withStatus(http.NotFoundHandler(), reads)
	const email, password = "reader@example.test", "reader-password"
	if err := accounts.Create(email, password, false); err != nil {
		t.Fatal(err)
	}
	token, err := accounts.Login(email, password)
	if err != nil {
		t.Fatal(err)
	}
	progress, err := reader.NewWithReader(db, reads)
	if err != nil {
		t.Fatal(err)
	}
	if err := progress.Save(1, "current", 5); err != nil {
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
	if _, err := tx.Exec("UPDATE progress SET page=6"); err != nil {
		t.Fatal(err)
	}
	page := make(chan int, 1)
	go func() {
		position, err := progress.Location(1, "current")
		if err != nil {
			page <- -1
			return
		}
		page <- position.Page
	}()
	select {
	case n := <-page:
		if n != 5 {
			t.Fatalf("resume read uncommitted progress: %d", n)
		}
	case <-time.After(time.Second):
		t.Fatal("resume waited for the scan writer")
	}
	scope := make(chan bool, 1)
	go func() {
		current, err := lib.Sources()
		scope <- err == nil && len(current) == 1 && current[0].ID == sources[0].ID
	}()
	select {
	case ok := <-scope:
		if !ok {
			t.Fatal("committed library scope unavailable")
		}
	case <-time.After(time.Second):
		t.Fatal("shelf scope waited for the write transaction")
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
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil).WithContext(ctx))
	if w.Code != http.StatusOK {
		t.Errorf("health check during write: %d", w.Code)
	}
	history, _, err := jobs.History(ctx, scan.HistoryWindow{})
	if err != nil || len(history) != 1 || history[0].State != "done" {
		t.Fatalf("task history during write: %+v, %v", history, err)
	}
}
