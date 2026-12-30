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

func memoryJobDB(t testing.TB) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	return db
}

func TestConcurrentRequestsShareScan(t *testing.T) {
	var events bytes.Buffer
	stop := obs.Start(&events, "info")
	db := memoryJobDB(t)
	release := make(chan struct{})
	jobs, err := NewJobs(db, db, func(_ context.Context, _ string, retryFailed bool, _ func(Progress), _ ...string) (Report, error) {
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
	db := memoryJobDB(t)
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
	db := memoryJobDB(t)
	started, release := make(chan struct{}), make(chan struct{})
	var passes []bool
	scope := Scope{LibraryID: "B0000002", LibraryName: "第二书库"}
	jobs, err := NewJobs(db, db, func(_ context.Context, libraryID string, retry bool, _ func(Progress), _ ...string) (Report, error) {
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
	db := memoryJobDB(t)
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
	db := memoryJobDB(t)
	_, err := db.Exec(`CREATE TABLE scan_jobs(id INTEGER PRIMARY KEY,state TEXT,started INTEGER,finished INTEGER,report TEXT,library_id TEXT,library_name TEXT,deep INTEGER,metadata INTEGER,analysis INTEGER);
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
	db := memoryJobDB(t)
	resume := make(chan struct{})
	next, finish := make(chan struct{}), make(chan struct{})
	calls := make(chan string, 3)
	jobs, err := NewJobs(db, db, func(_ context.Context, id string, _ bool, update func(Progress), _ ...string) (Report, error) {
		calls <- id
		if id == "" {
			<-resume
		} else {
			update(Progress{Phase: "archives", Total: 2})
			close(next)
			<-finish
		}
		return Report{Books: 2}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	firstID, err := jobs.Start(Scope{}, false)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = jobs.QueueFull("A0000001", "primary"); err != nil {
			t.Fatal(err)
		}
	}
	latest, err := jobs.Status(context.Background(), 0)
	close(resume)
	if err != nil || latest == nil || latest.Progress == nil || latest.Progress.Phase != "waitingScan" || latest.Kind != Full || len(latest.Running) != 2 {
		close(finish)
		t.Fatal(latest, err)
	}
	<-next
	previous, previousErr := jobs.Status(context.Background(), firstID)
	running, err := jobs.Status(context.Background(), 0)
	close(finish)
	jobs.Wait()
	if previousErr != nil || previous == nil || previous.State != "done" {
		t.Fatal("next scan started before previous completion was persisted", previous, previousErr)
	}
	if err != nil || running == nil || !running.ScanRunning || len(running.Running) != 1 ||
		running.Running[latest.ID] == nil || running.Running[latest.ID].Phase != "archives" {
		t.Fatal("queued scan was not promoted", running, err)
	}
	idle, err := jobs.Status(context.Background(), 0)
	if err != nil || idle == nil || idle.State != "done" || idle.ID != latest.ID || idle.ScanRunning || len(idle.Running) != 0 {
		t.Fatal("completed scan still active", idle, err)
	}
	if len(calls) != 2 || <-calls != "" || <-calls != "A0000001" {
		t.Fatal("activation lost or duplicated")
	}
}

func TestQueueFullWithRollsBackRegistrationAndJob(t *testing.T) {
	db := memoryJobDB(t)
	jobs, err := NewJobs(db, db, func(context.Context, string, bool, func(Progress), ...string) (Report, error) {
		t.Error("ran a scan without a committed registration")
		return Report{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA foreign_keys=ON;
 CREATE TABLE roots(id TEXT PRIMARY KEY, parent TEXT REFERENCES roots(id) DEFERRABLE INITIALLY DEFERRED);
 CREATE TRIGGER reject_job BEFORE INSERT ON scan_jobs WHEN NEW.library_id='job'
 BEGIN SELECT RAISE(ABORT, 'task unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"register", "job", "commit"} {
		id, err := jobs.QueueFullWith(stage, stage, func(tx *sql.Tx) error {
			var parent *string
			if stage == "commit" {
				missing := "missing"
				parent = &missing
			}
			_, err := tx.Exec("INSERT INTO roots VALUES(?,?)", stage, parent)
			if err == nil && stage == "register" {
				return errors.New("registration failed")
			}
			return err
		})
		jobs.Wait()
		if err == nil || id != 0 {
			t.Fatalf("%s failure returned job %d, error %v", stage, id, err)
		}
		var roots, tasks int
		err = db.QueryRow("SELECT (SELECT count(*) FROM roots), (SELECT count(*) FROM scan_jobs)").Scan(&roots, &tasks)
		if err != nil || roots != 0 || tasks != 0 {
			t.Fatalf("%s rollback: roots=%d tasks=%d err=%v", stage, roots, tasks, err)
		}
	}
}

func TestQueueFullWithRegistersWhileBusy(t *testing.T) {
	db := memoryJobDB(t)
	if _, err := db.Exec("CREATE TABLE roots(id TEXT PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var scanned []string
	jobs, err := NewJobs(db, db, func(_ context.Context, id string, _ bool, _ func(Progress), _ ...string) (Report, error) {
		if id == "" {
			<-release
			return Report{}, nil
		}
		scanned = append(scanned, id)
		var records int
		if err := db.QueryRow("SELECT count(*) FROM roots JOIN scan_jobs ON library_id=roots.id WHERE roots.id=?", id).Scan(&records); err != nil || records != 1 {
			t.Errorf("scan before registration: library=%s records=%d err=%v", id, records, err)
		}
		return Report{Books: 2}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Start(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	register := func(id string) (int64, error) {
		return jobs.QueueFullWith(id, id, func(tx *sql.Tx) error {
			_, err := tx.Exec("INSERT INTO roots VALUES(?)", id)
			return err
		})
	}
	first, errA := register("A0000001")
	second, errB := register("B0000002")
	duplicate, errDuplicate := register("A0000001")
	waiting, err := jobs.Status(context.Background(), first)
	close(release)
	jobs.Wait()
	if errA != nil || errB != nil || first == 0 || second <= first || errDuplicate == nil || duplicate != 0 {
		t.Fatalf("first=%d (%v) second=%d (%v) duplicate=%d (%v)", first, errA, second, errB, duplicate, errDuplicate)
	}
	if err != nil || waiting == nil || waiting.ID != first || waiting.Kind != Full || waiting.Progress == nil || waiting.Progress.Phase != "waitingScan" {
		t.Fatalf("first queued task: %+v %v", waiting, err)
	}
	done, err := jobs.Status(context.Background(), first)
	if err != nil || done == nil || done.State != "done" || done.Books != 2 || !reflect.DeepEqual(scanned, []string{"A0000001", "B0000002"}) {
		t.Fatalf("completed=%+v scans=%v err=%v", done, scanned, err)
	}
}

func TestRecentShowsLiveScanProgress(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "tasks.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	published, release := make(chan struct{}), make(chan struct{})
	advance, updated := make(chan struct{}), make(chan struct{})
	jobs, err := NewJobs(db, db, func(_ context.Context, _ string, _ bool, update func(Progress), _ ...string) (Report, error) {
		update(Progress{Phase: "archives", LibraryName: "Sample", Processed: 1, Total: 3, Published: 1, Discovered: 3})
		close(published)
		select {
		case <-advance:
			update(Progress{Phase: "archives", LibraryName: "Sample", Processed: 2, Total: 3, Published: 2, Discovered: 4})
			close(updated)
		case <-release:
		}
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
	close(advance)
	<-updated
	latest, err := jobs.Status(context.Background(), tasks[0].ID)
	if err != nil || latest == nil || latest.Progress == nil || latest.Progress.Processed != 2 ||
		latest.Progress.Published != 2 || latest.Progress.Discovered != 4 ||
		tasks[0].Progress.Processed != 1 || summaries[0].Progress.Processed != 1 ||
		tasks[0].Progress.Published != 1 || summaries[0].Progress.Discovered != 3 {
		t.Fatalf("unstable progress snapshots: first=%+v latest=%+v err=%v", tasks[0].Progress, latest, err)
	}
}

func TestStatusResponsiveDuringPageHandoff(t *testing.T) {
	db := memoryJobDB(t)
	jobs, err := NewJobs(db, db, func(_ context.Context, _ string, _ bool, _ func(Progress), _ ...string) (Report, error) {
		return Report{Books: 1}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	waiting, release := make(chan struct{}), make(chan struct{})
	jobs.QueuePages = func(PageTask) bool {
		close(waiting)
		<-release
		return false
	}
	id, err := jobs.Start(Scope{Kind: Full}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { close(release); jobs.Wait() }()
	<-waiting
	result := make(chan *Status, 1)
	go func() {
		status, err := jobs.Status(context.Background(), 0)
		if err != nil {
			t.Errorf("status: %v", err)
		}
		result <- status
	}()
	select {
	case status := <-result:
		if status == nil || !status.ScanRunning || status.Running[id] == nil || status.Running[id].Phase != "waitingPages" {
			t.Fatalf("waiting task disappeared: %+v", status)
		}
	case <-time.After(time.Second):
		t.Fatal("status poll blocked behind page handoff")
	}
}

func TestStatusReportsUnpublishedProgressAsNull(t *testing.T) {
	db := memoryJobDB(t)
	jobs, err := NewJobs(db, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Status can read the committed start just before the worker takes
	// ownership, or just before completion clears the live snapshot.
	id, err := jobs.insert(Scope{Kind: Full}, time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	status, err := jobs.Status(context.Background(), 0)
	if err != nil || status == nil || status.State != "running" || status.ID != id {
		t.Fatal(status, err)
	}
	if progress, ok := status.Running[id]; !ok || progress != nil || status.Progress != nil {
		t.Fatalf("running job without a progress snapshot disappeared: %+v", status)
	}
}

func TestStatusUsesSameProgressForLatestAndRunning(t *testing.T) {
	db := memoryJobDB(t)
	jobs, err := NewJobs(db, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	task := PageTask{Started: time.Now(), Scope: Scope{Kind: Full}}
	processed := 0
	if err := jobs.BeginPages(&task, func() Progress {
		processed++
		return Progress{Phase: "imageIndex", Processed: processed, Total: 10}
	}); err != nil {
		t.Fatal(err)
	}
	status, err := jobs.Status(context.Background(), 0)
	if err != nil || status == nil || status.ScanRunning || status.Progress == nil ||
		!reflect.DeepEqual(status.Progress, status.Running[task.ID]) {
		t.Fatalf("inconsistent page counts in one response: %+v, %v", status, err)
	}
	if err := jobs.FinishPages(task, false, nil); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkScanProgress50000(b *testing.B) {
	db := memoryJobDB(b)
	jobs, err := NewJobs(db, db, func(_ context.Context, _ string, _ bool, update func(Progress), _ ...string) (Report, error) {
		for i := range 50000 {
			update(Progress{Phase: "archives", LibraryName: "Sample", Processed: i, Total: 50000})
		}
		return Report{Books: 50000}, nil
	})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := jobs.Start(Scope{}, false); err != nil {
			b.Fatal(err)
		}
		jobs.Wait()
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
	jobs, err := NewJobs(db, db, func(_ context.Context, id string, _ bool, _ func(Progress), dirs ...string) (Report, error) {
		fallback++
		if id != "A0000001" {
			t.Errorf("unexpected library %s", id)
		}
		return Report{Books: 4}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var completed int
	id, err := jobs.StartChanges(Scope{LibraryID: "A0000001"}, ChangeJob{Run: func(context.Context, func(Progress)) (Report, error) {
		<-release
		return Report{}, errors.New("directory disappeared")
	}, Done: func(r Report, e error, reconciled bool) {
		if !reconciled || e != nil || r.Books != 4 {
			t.Errorf("live fallback completion: %+v, %v, reconciled=%v", r, e, reconciled)
		}
		completed++
	}})
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	_, busy := jobs.Start(Scope{LibraryID: "A0000001"}, false)
	close(release)
	jobs.Wait()
	if !errors.Is(busy, ErrBusy) || fallback != 1 || completed != 1 {
		t.Fatalf("manual scan error=%v fallback runs=%d completions=%d", busy, fallback, completed)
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
	jobs, err := NewJobs(db, db, func(_ context.Context, _ string, _ bool, _ func(Progress), _ ...string) (Report, error) {
		<-release
		return Report{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := Scope{LibraryID: "A0000001"}
	first, err := jobs.Start(scope, false)
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	_, busy := jobs.StartChanges(scope, ChangeJob{})
	close(release)
	jobs.Wait()
	if !errors.Is(busy, ErrBusy) {
		t.Fatalf("expected busy, got %v", busy)
	}
	second, err := jobs.StartChanges(scope, ChangeJob{})
	jobs.Wait()
	if err != nil || second == first {
		t.Fatalf("expected new job, got %d, %v", second, err)
	}
}

func TestCancelOnlySelectedJobs(t *testing.T) {
	db := memoryJobDB(t)
	entered := make(chan struct{})
	jobs, err := NewJobs(db, db, func(ctx context.Context, id string, retry bool, _ func(Progress), _ ...string) (Report, error) {
		if id == "first" && !retry {
			close(entered)
			select {
			case <-ctx.Done():
				return Report{Books: 1}, ctx.Err()
			case <-time.After(2 * time.Second):
				return Report{}, errors.New("not stopped")
			}
		}
		if id != "last" {
			t.Errorf("unexpected run: %s retry=%v", id, retry)
		}
		return Report{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := jobs.Start(Scope{Kind: Full, LibraryID: "first"}, false)
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	if _, err = jobs.Start(Scope{Kind: Full, LibraryID: "first"}, true); err != nil {
		t.Fatal(err)
	}
	next, err := jobs.QueueFullWith("next", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	last, err := jobs.QueueFullWith("last", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{next, first} {
		if err := jobs.Cancel(id); err != nil {
			t.Fatal(err)
		}
	}
	jobs.Wait()
	reopened, err := NewJobs(db, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	for id, state := range map[int64]string{first: "canceled", next: "canceled", last: "done"} {
		status, err := reopened.Status(context.Background(), id)
		if err != nil || status.State != state || id == first && status.Books != 1 {
			t.Fatal(status, err)
		}
	}
	if !errors.Is(jobs.Cancel(last), ErrNotRunning) {
		t.Fatal("cannot cancel terminal job")
	}
}
