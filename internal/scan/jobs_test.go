package scan

import (
	"database/sql"
	_ "github.com/mattn/go-sqlite3"
	"testing"
)

func TestConcurrentRequestsShareScan(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	release := make(chan struct{})
	jobs, err := NewJobs(db, func() (Report, error) {
		<-release
		return Report{Books: 2, Opened: 1, Errors: []string{"damaged.cbz"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := jobs.Start()
	if err != nil {
		t.Fatal(err)
	}
	second, err := jobs.Start()
	if err != nil || second != first {
		t.Fatalf("duplicate: %d %v", second, err)
	}
	close(release)
	jobs.Wait()
	reopened, err := NewJobs(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	history, err := reopened.Recent()
	if err != nil || len(history) != 1 || history[0].State != "warning" || history[0].Report.Opened != 1 || len(history[0].Report.Errors) != 1 {
		t.Fatalf("history: %+v %v", history, err)
	}
}
