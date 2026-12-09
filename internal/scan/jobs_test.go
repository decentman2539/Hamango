package scan

import (
	"context"
	"database/sql"
	"errors"
	_ "github.com/mattn/go-sqlite3"
	"reflect"
	"testing"
	"time"
)

func TestConcurrentRequestsShareScan(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	release := make(chan struct{})
	jobs, err := NewJobs(db, func(retryFailed bool) (Report, error) {
		<-release
		return Report{Books: 2, Opened: 1, Errors: []string{"damaged.cbz"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := jobs.Start(false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := jobs.Start(false)
	if err != nil || second != first {
		t.Fatalf("duplicate: %d %v", second, err)
	}
	close(release)
	jobs.Wait()
	reopened, err := NewJobs(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	history, err := reopened.Recent(context.Background())
	if err != nil || len(history) != 1 || history[0].State != "warning" || history[0].Report.Opened != 1 || len(history[0].Report.Errors) != 1 {
		t.Fatalf("history: %+v %v", history, err)
	}
}

func TestStartupWarningInTaskHistory(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	jobs, err := NewJobs(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	report := Report{Books: 6, Opened: 7, Errors: []string{"chapter.pdf: missing pdfinfo"}}
	if err := jobs.RecordStartup(time.Now().Add(-time.Second), report); err != nil {
		t.Fatal(err)
	}
	history, err := jobs.Recent(context.Background())
	if err != nil || len(history) != 1 || history[0].State != "warning" || history[0].Started >= history[0].Finished || !reflect.DeepEqual(history[0].Report, report) {
		t.Fatal(history, err)
	}
}

func TestRetryDuringScanRechecksFailedArchives(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	started, release := make(chan struct{}), make(chan struct{})
	var passes []bool
	jobs, err := NewJobs(db, func(retry bool) (Report, error) {
		passes = append(passes, retry)
		if !retry {
			close(started)
			<-release
			return Report{Directories: 2, Books: 1, Opened: 1, OpenReasons: map[string]int{"unindexed": 1}, Errors: []string{"invalid zip"}}, nil
		}
		return Report{Directories: 3, Books: 2, Opened: 1, OpenReasons: map[string]int{"retry": 1}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := jobs.Start(false)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	for i := 0; i < 2; i++ {
		id, err := jobs.Start(true)
		if id != first || err != nil {
			t.Fatal(id, err)
		}
	}
	close(release)
	jobs.Wait()
	history, err := jobs.Recent(context.Background())
	if err != nil || !reflect.DeepEqual(passes, []bool{false, true}) || len(history) != 1 || history[0].State != "done" || history[0].Report.Directories != 5 || history[0].Report.Opened != 2 || history[0].Report.Books != 2 {
		t.Fatal(passes, history, err)
	}
	if report := history[0].Report; len(report.Errors) != 0 ||
		!reflect.DeepEqual(report.OpenReasons, map[string]int{"unindexed": 1, "retry": 1}) {
		t.Fatalf("retry report: %+v", report)
	}
}

func TestRecentHonorsCancellation(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	jobs, err := NewJobs(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	waitCount := db.Stats().WaitCount
	if _, err := jobs.Recent(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Recent error = %v, want context.DeadlineExceeded", err)
	}
	if db.Stats().WaitCount != waitCount+1 {
		t.Fatal("Recent did not wait for a connection")
	}
}
