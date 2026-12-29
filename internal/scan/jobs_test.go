package scan

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	obs "hamango/internal/observability"
)

func TestConcurrentRequestsShareScan(t *testing.T) {
	var events bytes.Buffer
	stop := obs.Start(&events, "info")
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	release := make(chan struct{})
	jobs, err := NewJobs(db, db, func(_ string, retryFailed bool, _ func(Progress), _ ...string) (Report, error) {
		<-release
		return Report{Books: 2, Opened: 1, Errors: []string{"damaged.cbz"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := jobs.Start(Scope{}, false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := jobs.Start(Scope{}, false)
	if err != nil || second != first {
		t.Fatalf("duplicate: %d %v", second, err)
	}
	close(release)
	jobs.Wait()
	stop()
	if strings.Contains(events.String(), "damaged.cbz") || !strings.Contains(events.String(), `"msg":"scan.finish"`) || !strings.Contains(events.String(), `"state":"warning"`) || !strings.Contains(events.String(), `"job_id":1`) {
		t.Fatal(events.String())
	}
	reopened, err := NewJobs(db, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	history, _, err := reopened.History(context.Background(), HistoryWindow{})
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
	jobs, err := NewJobs(db, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	report := Report{Books: 6, Opened: 7, Errors: []string{"chapter.pdf: missing pdfinfo"}}
	if err := jobs.RecordStartup(time.Now().Add(-time.Second), report); err != nil {
		t.Fatal(err)
	}
	history, _, err := jobs.History(context.Background(), HistoryWindow{})
	if err != nil || len(history) != 1 || history[0].State != "warning" || history[0].Started >= history[0].Finished || !reflect.DeepEqual(history[0].Report, report) {
		t.Fatal(history, err)
	}
	summaries, err := jobs.RecentSummaries(context.Background())
	if err != nil || len(summaries) != 1 || summaries[0].Issues != 1 || summaries[0].ID != history[0].ID {
		t.Fatal(summaries, err)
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
	scope := Scope{LibraryID: "B0000002", LibraryName: "第二书库"}
	jobs, err := NewJobs(db, db, func(libraryID string, retry bool, _ func(Progress), _ ...string) (Report, error) {
		if libraryID != scope.LibraryID {
			return Report{}, errors.New("unexpected library")
		}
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
	first, err := jobs.Start(scope, false)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if _, err := jobs.Start(Scope{}, true); !errors.Is(err, ErrBusy) {
		t.Errorf("different scope: %v", err)
	}
	for i := 0; i < 2; i++ {
		id, err := jobs.Start(scope, true)
		if id != first || err != nil {
			t.Fatal(id, err)
		}
	}
	close(release)
	jobs.Wait()
	history, _, err := jobs.History(context.Background(), HistoryWindow{})
	if err != nil || !reflect.DeepEqual(passes, []bool{false, true}) || len(history) != 1 || history[0].Scope != scope || history[0].State != "done" || history[0].Report.Directories != 5 || history[0].Report.Opened != 2 || history[0].Report.Books != 2 {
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
	jobs, err := NewJobs(db, db, nil)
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
	if _, _, err := jobs.History(ctx, HistoryWindow{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Recent error = %v, want context.DeadlineExceeded", err)
	}
	if db.Stats().WaitCount != waitCount+1 {
		t.Fatal("Recent did not wait for a connection")
	}
}

func TestMaintenanceKindMigratesOldHistory(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE scan_jobs(id INTEGER PRIMARY KEY,state TEXT,started INTEGER,finished INTEGER,report TEXT,library_id TEXT,library_name TEXT,deep INTEGER,metadata INTEGER,analysis INTEGER);
 INSERT INTO scan_jobs VALUES(1,'done',1,2,'{}','A0000001','Primary',1,0,0),(2,'done',1,2,'{}','A0000001','Primary',0,1,0),(3,'done',1,2,'{}','A0000001','Primary',0,0,1),(4,'done',1,2,'{}','','',0,0,0)`)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := NewJobs(db, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	history, _, err := jobs.History(context.Background(), HistoryWindow{})
	if err != nil || len(history) != 4 {
		t.Fatal(history, err)
	}
	for i, want := range []Kind{Scan, Analysis, Metadata, DeepScan} {
		if history[i].Kind != want {
			t.Fatalf("job %d kind %q, want %q", history[i].ID, history[i].Kind, want)
		}
	}
	_, err = db.Exec(`UPDATE scan_jobs SET kind='imageIndex',state='warning',report='{"books":3,"pages":45,"errors":["missing"]}' WHERE id=4`)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err = NewJobs(db, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	history, _, err = jobs.History(context.Background(), HistoryWindow{})
	if err != nil || history[0].Kind != Full || history[0].Report.Indexed != 3 || history[0].Report.Pages != 45 || len(history[0].Report.Errors) != 1 || history[0].State != "warning" {
		t.Fatal(history, err)
	}
}

func TestActivationQueuesBehindScan(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	resume := make(chan struct{})
	calls := make(chan string, 3)
	jobs, err := NewJobs(db, db, func(id string, _ bool, _ func(Progress), _ ...string) (Report, error) {
		calls <- id
		<-resume
		return Report{Books: 2}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = jobs.Start(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = jobs.QueueFull("A0000001", "primary"); err != nil {
			t.Fatal(err)
		}
	}
	latest, err := jobs.Status(context.Background(), 0)
	close(resume)
	jobs.Wait()
	if err != nil || latest == nil || latest.Progress == nil || latest.Progress.Phase != "waitingScan" || latest.Kind != Full || len(latest.Running) != 2 {
		t.Fatal(latest, err)
	}
	if len(calls) != 2 || <-calls != "" || <-calls != "A0000001" {
		t.Fatal("activation lost or duplicated")
	}
}

func TestRecentShowsLiveScanProgress(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "tasks.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	published, release := make(chan struct{}), make(chan struct{})
	jobs, err := NewJobs(db, db, func(_ string, _ bool, update func(Progress), _ ...string) (Report, error) {
		update(Progress{Phase: "archives", LibraryName: "Sample", Processed: 1, Total: 3})
		close(published)
		<-release
		return Report{Books: 3}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Start(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	defer func() { close(release); jobs.Wait() }()
	<-published
	tasks, _, err := jobs.History(context.Background(), HistoryWindow{})
	if err != nil || len(tasks) != 1 || tasks[0].Progress == nil || tasks[0].Progress.Processed != 1 || tasks[0].Progress.Total != 3 {
		t.Fatalf("live progress = %+v, %v", tasks, err)
	}
	summaries, err := jobs.RecentSummaries(context.Background())
	if err != nil || len(summaries) != 1 || summaries[0].Issues != 0 || !reflect.DeepEqual(summaries[0].Progress, tasks[0].Progress) {
		t.Fatalf("live summary = %+v, %v", summaries, err)
	}
}

func TestChangeJobFallsBackAndDoesNotAbsorbManualScan(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fallback := 0
	release := make(chan struct{})
	jobs, err := NewJobs(db, db, func(id string, _ bool, _ func(Progress), dirs ...string) (Report, error) {
		fallback++
		if id != "A0000001" {
			t.Errorf("unexpected library %s", id)
		}
		return Report{Books: 4}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	id, err := jobs.StartChanges(Scope{LibraryID: "A0000001"}, false, func(func(Progress)) (Report, error) {
		<-release
		return Report{}, errors.New("directory disappeared")
	})
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	_, busy := jobs.Start(Scope{LibraryID: "A0000001"}, false)
	close(release)
	jobs.Wait()
	if !errors.Is(busy, ErrBusy) || fallback != 1 {
		t.Fatalf("manual scan error=%v fallback runs=%d", busy, fallback)
	}
	recent, _, err := jobs.History(context.Background(), HistoryWindow{})
	if err != nil || len(recent) != 1 || recent[0].ID != id || recent[0].State != "done" || recent[0].Report.Books != 4 {
		t.Fatalf("history: %+v %v", recent, err)
	}
}

func TestWatcherReconcileWaitsForActiveScan(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	release := make(chan struct{})
	jobs, err := NewJobs(db, db, func(_ string, _ bool, _ func(Progress), _ ...string) (Report, error) { <-release; return Report{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	scope := Scope{LibraryID: "A0000001"}
	first, err := jobs.Start(scope, false)
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	_, busy := jobs.StartReconcile(scope)
	close(release)
	jobs.Wait()
	if !errors.Is(busy, ErrBusy) {
		t.Fatalf("expected busy, got %v", busy)
	}
	second, err := jobs.StartReconcile(scope)
	jobs.Wait()
	if err != nil || second == first {
		t.Fatalf("expected new job, got %d, %v", second, err)
	}
}
