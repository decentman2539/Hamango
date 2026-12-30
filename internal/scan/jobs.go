package scan

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	obs "hamango/internal/observability"
)

type Report struct {
	// Internal recovery hints. Archive warnings alone do not invalidate a baseline.
	WalkFailed  bool           `json:"-"`
	RetryPaths  []string       `json:"-"`
	ImageIDs    []string       `json:"-"`
	RunID       string         `json:"-"`
	OpenReasons map[string]int `json:"openReasons,omitempty"`
	Directories int            `json:"directories,omitempty"`
	Books       int            `json:"books"`
	Opened      int            `json:"opened"`
	Indexed     int            `json:"indexed,omitempty"`
	Pages       int            `json:"pages,omitempty"`
	Errors      []string       `json:"errors"`
}

type Kind string

const (
	Scan     Kind = ""
	DeepScan Kind = "deep"
	Metadata Kind = "metadata"
	Analysis Kind = "analysis"
	Full     Kind = "full"
)

type Scope struct {
	Kind        Kind   `json:"kind,omitempty"`
	LibraryID   string `json:"libraryId,omitempty"`
	Directory   string `json:"directory,omitempty"`
	LibraryName string `json:"libraryName,omitempty"`
}

var ErrNotRunning = errors.New("任务未在运行")

var ErrBusy = errors.New("已有扫描任务，请稍后重试")

type Progress struct {
	Phase       string `json:"phase"`
	LibraryName string `json:"libraryName,omitempty"`
	Processed   int    `json:"processed"`
	Total       int    `json:"total"`
	Published   int    `json:"published,omitempty"`
	Discovered  int    `json:"discovered,omitempty"`
	Pages       int    `json:"pages,omitempty"`
}

type liveProgress struct {
	mu       sync.Mutex // History can read this with a DB cursor open. Never wait for Jobs.mu here.
	id       int64
	progress Progress
}

// Scans update once per archive, whereas clients poll roughly once per
// second. Allocate snapshots only for readers, not for every update.
func (live *liveProgress) set(id int64, p Progress) {
	live.mu.Lock()
	live.id, live.progress = id, p
	live.mu.Unlock()
}

func (live *liveProgress) snapshot(id int64) *Progress {
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.id != id {
		return nil
	}
	p := live.progress
	return &p
}

// PageTask carries the original job through the optional page phase.
type PageTask struct {
	Context context.Context // User cancellation, independent of the server lifetime.
	ID      int64
	Started time.Time
	Scope   Scope
	Report  Report
	Retry   bool
}

func (t PageTask) Full() bool { return t.Scope.Kind == Full || t.Scope.Kind == DeepScan }

type imageProgress struct {
	started int64
	id      int64
	scope   Scope
	read    func() Progress
}

type jobStatus struct {
	Progress *Progress `json:"progress,omitempty"`
	Scope
	ID       int64  `json:"id"`
	State    string `json:"state"`
	Started  int64  `json:"started"`
	Finished int64  `json:"finished"`
}

type Job struct {
	jobStatus
	Report Report `json:"report"`
}

type JobSummary struct {
	jobStatus
	Issues int `json:"issues"`
}

// Status is the small part of a job used while polling and on completion.
type Status struct {
	Kind        Kind                `json:"kind,omitempty"`
	Running     map[int64]*Progress `json:"running,omitempty"`
	ScanRunning bool                `json:"scanRunning,omitempty"`
	ID          int64               `json:"id"`
	State       string              `json:"state"`
	Progress    *Progress           `json:"progress,omitempty"`
	Books       int                 `json:"books"`
	Opened      int                 `json:"opened"`
	Unindexed   int                 `json:"unindexed"`
}

type refreshFunc func(ctx context.Context, libraryID string, retryFailed bool, update func(Progress), directories ...string) (Report, error)

type Jobs struct {
	// Bound before serving. The catalog owns the page queue, not the directory slot.
	QueuePages      func(PageTask) bool
	CancelPages     func(int64) (PageTask, bool) // Remove only if still queued.
	controls        map[int64]jobControl         // Directory and page owners, guarded by mu.
	DiscardPages    func([]string)               // Unblock consumers of already published checkpoints on failure.
	waiting         sync.Map                     // Job ID to pending phase; readable with a DB cursor open.
	fullQueue       []queuedScan
	live            liveProgress
	image           atomic.Pointer[imageProgress]
	db, reads       *sql.DB
	refresh         refreshFunc
	maintenance     map[Kind]func(context.Context, string) (Report, error)
	mu              sync.Mutex
	active          atomic.Int64 // Written under mu; status polls must not wait for page handoff.
	activeScope     Scope
	activeExclusive bool
	retryRequested  bool
	drained         chan struct{} // Shared by all directory jobs in one uninterrupted run.
}

func NewJobs(db, reads *sql.DB, refresh refreshFunc, maintenance ...map[Kind]func(context.Context, string) (Report, error)) (*Jobs, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS scan_jobs(id INTEGER PRIMARY KEY,state TEXT NOT NULL,started INTEGER NOT NULL,finished INTEGER NOT NULL DEFAULT 0,report TEXT NOT NULL DEFAULT '{}')`)
	if err != nil {
		return nil, err
	}
	for _, column := range []struct{ name, definition string }{
		{"kind", "TEXT NOT NULL DEFAULT ''"}, {"library_id", "TEXT NOT NULL DEFAULT ''"}, {"library_name", "TEXT NOT NULL DEFAULT ''"}, {"directory", "TEXT NOT NULL DEFAULT ''"},
	} {
		var exists bool
		if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('scan_jobs') WHERE name=?)", column.name).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			if _, err := db.Exec("ALTER TABLE scan_jobs ADD COLUMN " + column.name + " " + column.definition); err != nil {
				return nil, err
			}
		}
	}
	for _, kind := range []Kind{Analysis, Metadata, DeepScan} {
		var exists bool
		if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('scan_jobs') WHERE name=?)", kind).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			if _, err := db.Exec("UPDATE scan_jobs SET kind=? WHERE kind='' AND "+string(kind)+"=1", kind); err != nil {
				return nil, err
			}
		}
	}
	// Older standalone image records covered the enabled catalog. Keep their
	// original counts and warnings while folding them into full scan history.
	if _, err := db.Exec(`UPDATE scan_jobs SET kind='full',report=json_set(report,'$.indexed',coalesce(json_extract(report,'$.books'),0)) WHERE kind='imageIndex'`); err != nil {
		return nil, err
	}
	result, err := db.Exec("UPDATE scan_jobs SET state='interrupted',finished=? WHERE state='running'", time.Now().UnixMilli())
	if err == nil {
		if count, _ := result.RowsAffected(); count > 0 {
			obs.Warn(context.Background(), "scan.interrupted", "interrupted", slog.Int64("count", count))
		}
	}
	jobs := &Jobs{controls: make(map[int64]jobControl), db: db, reads: reads, refresh: refresh}
	if len(maintenance) > 0 {
		jobs.maintenance = maintenance[0]
	}
	return jobs, err
}

func (j *Jobs) Start(scope Scope, retryFailed bool) (int64, error) {
	if scope.Directory != "" {
		if scope.Kind != Scan || scope.LibraryID == "" || j.refresh == nil {
			return 0, errors.New("无效的目录扫描任务")
		}
		return j.start(scope, retryFailed, true, []string{scope.Directory}, nil)
	}
	return j.start(scope, retryFailed, false, nil, nil)
}

type jobControl struct {
	ctx    context.Context
	cancel context.CancelFunc
}

// Called under mu. The same cancellation signal follows a scan into page work.
func (j *Jobs) track(id int64) context.Context {
	if c, ok := j.controls[id]; ok {
		return c.ctx
	}
	ctx, cancel := context.WithCancel(context.Background())
	j.controls[id] = jobControl{ctx, cancel}
	return ctx
}

// Cancel never waits for running I/O. Queued jobs have no worker to finish them.
func (j *Jobs) Cancel(id int64) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	var task PageTask
	if c, ok := j.controls[id]; ok {
		c.cancel()
		if _, waiting := j.waiting.Load(id); !waiting || j.CancelPages == nil {
			return nil
		}
		var removed bool
		task, removed = j.CancelPages(id)
		if !removed {
			return nil
		}
	} else {
		i := slices.IndexFunc(j.fullQueue, func(q queuedScan) bool { return q.id == id })
		if i < 0 {
			return ErrNotRunning
		}
		task.Scope = j.fullQueue[i].scope
		task.Started = j.fullQueue[i].started
		j.fullQueue = slices.Delete(j.fullQueue, i, i+1)
	}
	j.waiting.Delete(id)
	state, encoded := scanResult(task.Report, context.Canceled)
	reportJob(id, task.Scope, task.Started, state, task.Report, context.Canceled)
	return j.finish(id, state, encoded)
}

type queuedScan struct {
	started time.Time
	id      int64
	scope   Scope
}

// Enabling search is already committed. Unlike a manual request, the scan
// cannot be rejected as busy or merged with a scan that already visited it.
func (j *Jobs) QueueFull(libraryID, name string) error {
	_, err := j.QueueFullWith(libraryID, name, nil)
	return err
}

// QueueFullWith commits a new library and its initial scan together. Only
// already registered libraries (nil callback) can share a pending scan.
// The caller must serialize source reads until its in-memory settings are ready.
func (j *Jobs) QueueFullWith(libraryID, name string, register func(*sql.Tx) error) (int64, error) {
	if j.refresh == nil {
		return 0, errors.New("书库扫描不可用")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	scope := Scope{Kind: Full, LibraryID: libraryID, LibraryName: name}
	if register == nil {
		for _, next := range j.fullQueue {
			if next.scope.LibraryID == libraryID {
				return next.id, nil
			}
		}
	}
	started := time.Now()
	id, err := j.insert(scope, started, register)
	if err != nil {
		return 0, err
	}
	if j.active.Load() == 0 {
		j.launch(id, scope, false, false, nil, nil)
	} else {
		j.waiting.Store(id, "waitingScan")
		j.fullQueue = append(j.fullQueue, queuedScan{started, id, scope})
	}
	return id, nil
}

// ChangeJob owns one notification batch. A nil Run requests a baseline.
// Done sees the final directory result, including any live fallback.
type ChangeJob struct {
	Scheduled bool
	Run       func(context.Context, func(Progress)) (Report, error)
	Done      func(report Report, err error, fallback bool)
}

// StartChanges must not coalesce with a scan already past these paths.
func (j *Jobs) StartChanges(scope Scope, changes ChangeJob) (int64, error) {
	if scope.Kind != Scan || scope.LibraryID == "" || scope.Directory != "" || changes.Run == nil && j.refresh == nil {
		return 0, errors.New("无效的增量扫描任务")
	}
	return j.start(scope, false, true, nil, &changes)
}

func (j *Jobs) start(scope Scope, retryFailed, exclusive bool, directories []string, changes *ChangeJob) (int64, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if scope.Kind != Scan && scope.Kind != Full && j.maintenance[scope.Kind] == nil {
		return 0, errors.New("书库维护操作不可用")
	}
	if active := j.active.Load(); active != 0 {
		if j.controls[active].ctx.Err() != nil || j.activeExclusive || exclusive || j.activeScope.LibraryID != scope.LibraryID || j.activeScope.Kind != scope.Kind {
			return 0, ErrBusy
		}
		if retryFailed {
			j.retryRequested = true
		}
		obs.Event(context.Background(), "scan.coalesced", time.Now(), nil, slog.Int64("job_id", active), slog.Bool("retry_failed", retryFailed))
		return active, nil
	}
	id, err := j.insert(scope, time.Now(), nil)
	if err != nil {
		return 0, err
	}
	j.launch(id, scope, retryFailed, exclusive, directories, changes)
	return id, nil
}

func (j *Jobs) launch(id int64, scope Scope, retryFailed, exclusive bool, directories []string, changes *ChangeJob) {
	// Publish the new owner before dropping a queued task's waiting marker,
	// and drop the marker before its worker can report live progress.
	j.active.Store(id)
	j.waiting.Delete(id)
	j.activeScope = scope
	j.activeExclusive = exclusive
	j.retryRequested = retryFailed
	if j.drained == nil {
		j.drained = make(chan struct{})
	}
	go j.run(j.track(id), id, scope, retryFailed, directories, changes)
}

func (j *Jobs) insert(scope Scope, started time.Time, register func(*sql.Tx) error) (int64, error) {
	exec := j.db.Exec
	var tx *sql.Tx
	if register != nil {
		var err error
		tx, err = j.db.Begin()
		if err != nil {
			return 0, err
		}
		defer tx.Rollback()
		if err := register(tx); err != nil {
			return 0, err
		}
		exec = tx.Exec
	}
	result, err := exec("INSERT INTO scan_jobs(state,started,library_id,library_name,kind,directory) VALUES('running',?,?,?,?,?)", started.UnixMilli(), scope.LibraryID, scope.LibraryName, scope.Kind, scope.Directory)
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// Hand off after publishing the catalog, without waiting for a previous
// scan to finish indexing. No database write is needed at this boundary.
func (j *Jobs) queuePages(task PageTask) bool {
	if j.QueuePages == nil {
		return false
	}
	task.Context = j.track(task.ID)
	j.waiting.Store(task.ID, "waitingPages")
	if j.QueuePages(task) {
		return true
	}
	j.waiting.Delete(task.ID)
	return false
}

func (j *Jobs) BeginPages(task *PageTask, read func() Progress) error {
	if task.ID == 0 {
		id, err := j.insert(task.Scope, task.Started, nil)
		if err != nil {
			return err
		}
		task.ID = id
		j.mu.Lock()
		task.Context = j.track(id)
		j.mu.Unlock()
	}
	j.image.Store(&imageProgress{task.Started.UnixMilli(), task.ID, task.Scope, read})
	j.waiting.Delete(task.ID)
	return nil
}

func (j *Jobs) FinishPages(task PageTask, interrupted bool, failure error) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	defer j.image.Store(nil)
	if task.Context != nil && task.Context.Err() != nil {
		failure = context.Canceled
	}
	state, encoded := scanResult(task.Report, failure)
	if interrupted && state != "canceled" {
		state = "interrupted"
	}
	reportJob(task.ID, task.Scope, task.Started, state, task.Report, failure)
	return j.finish(task.ID, state, encoded)
}

func (j *Jobs) finish(id int64, state string, encoded []byte) error {
	if control, ok := j.controls[id]; ok {
		control.cancel()
		delete(j.controls, id)
	}
	_, err := j.db.Exec("UPDATE scan_jobs SET state=?,finished=?,report=? WHERE id=?", state, time.Now().UnixMilli(), string(encoded), id)
	return err
}

func (j *Jobs) run(ctx context.Context, id int64, scope Scope, retryFailed bool, directories []string, changes *ChangeJob) {
	started := time.Now()
	obs.Event(context.Background(), "scan.start", started, nil, slog.Int64("job_id", id), slog.String("library_id", scope.LibraryID), slog.String("kind", scope.kindName()), slog.Bool("retry_failed", retryFailed), slog.Bool("directory_batch", len(directories) != 0), slog.Bool("explicit_directory", scope.Directory != ""), slog.Bool("scheduled", changes != nil && changes.Scheduled))
	last := started
	update := func(progress Progress) {
		j.live.set(id, progress)
		if time.Since(last) >= 30*time.Second {
			last = time.Now()
			obs.Event(context.Background(), "scan.progress", started, nil, slog.Int64("job_id", id), slog.String("phase", progress.Phase),
				slog.Int("processed", progress.Processed), slog.Int("total", progress.Total), slog.Int("published", progress.Published), slog.Int("discovered", progress.Discovered))
		}
	}
	var report Report
	var err error
	var fallback bool
	if changes != nil && changes.Run != nil {
		report, err = changes.Run(ctx, update)
		// A live notification has no future deadline to recover missed events.
		if err != nil && ctx.Err() == nil && !changes.Scheduled && j.refresh != nil {
			obs.Event(context.Background(), "scan.reconcile", started, err, slog.Int64("job_id", id))
			fallback = true
			report, err = j.refresh(ctx, scope.LibraryID, false, update)
		}
	} else if scope.Kind == Scan || scope.Kind == Full {
		report, err = j.refresh(ctx, scope.LibraryID, retryFailed, update, directories...)
	} else {
		report, err = j.maintenance[scope.Kind](ctx, scope.LibraryID)
	}
	// Completion may lock the watcher, which can submit work under its
	// own lock. Hand back retries before locking Jobs or admitting another scan.
	if changes != nil && changes.Done != nil {
		changes.Done(report, err, fallback)
	}
	j.mu.Lock()
	if (scope.Kind == Scan || scope.Kind == Full) && j.retryRequested && !retryFailed && ctx.Err() == nil {
		j.mu.Unlock()
		first := report
		obs.Event(context.Background(), "scan.retry", started, err, slog.Int64("job_id", id), slog.String("run_id", report.RunID))
		report, err = j.refresh(ctx, scope.LibraryID, true, update)
		report.ImageIDs = append(first.ImageIDs, report.ImageIDs...)
		report.Opened += first.Opened
		report.Directories += first.Directories
		for reason, count := range first.OpenReasons {
			if report.OpenReasons == nil {
				report.OpenReasons = make(map[string]int)
			}
			report.OpenReasons[reason] += count
		}
		j.mu.Lock()
	}
	defer j.mu.Unlock()
	defer func() {
		j.live.set(0, Progress{})
		if len(j.fullQueue) == 0 {
			j.active.Store(0)
			close(j.drained)
			j.drained = nil
			return
		}
		next := j.fullQueue[0]
		j.fullQueue = j.fullQueue[1:]
		j.launch(next.id, next.scope, false, false, nil, nil)
	}()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err == nil && j.queuePages(PageTask{ID: id, Started: started, Scope: scope, Report: report, Retry: j.retryRequested}) {
		return
	}
	if len(report.ImageIDs) > 0 && j.DiscardPages != nil {
		j.DiscardPages(report.ImageIDs)
	}
	state, encoded := scanResult(report, err)
	reportJob(id, scope, started, state, report, err)
	if err = j.finish(id, state, encoded); err != nil {
		obs.Event(context.Background(), "scan.persist", started, err, slog.Int64("job_id", id))
	}
}

func (scope Scope) kindName() string {
	if scope.Kind == Scan {
		return "scan"
	}
	return string(scope.Kind)
}
func reportJob(id int64, scope Scope, started time.Time, state string, report Report, err error) {
	obs.Event(context.Background(), "scan.finish", started, err, slog.Int64("job_id", id), slog.String("run_id", report.RunID), slog.String("kind", scope.kindName()), slog.String("library_id", scope.LibraryID), slog.String("state", state), slog.Int("books", report.Books), slog.Int("opened", report.Opened), slog.Int("indexed", report.Indexed), slog.Int("pages", report.Pages), slog.Any("open_reasons", report.OpenReasons), slog.Int("directories", report.Directories), slog.Int("warnings", len(report.Errors)))
}

func scanResult(report Report, err error) (string, []byte) {
	state := "done"
	if errors.Is(err, context.Canceled) {
		state = "canceled"
	} else if err != nil {
		state = "failed"
		report.Errors = append(report.Errors, err.Error())
	} else if len(report.Errors) > 0 {
		state = "warning"
	}
	encoded, _ := json.Marshal(report)
	return state, encoded
}

func (j *Jobs) RecordStartup(started time.Time, report Report) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	scope := Scope{Kind: Full}
	id, err := j.insert(scope, started, nil)
	if err != nil {
		return err
	}
	if j.queuePages(PageTask{ID: id, Started: started, Scope: scope, Report: report}) {
		return nil
	}
	state, encoded := scanResult(report, nil)
	reportJob(id, scope, started, state, report, nil)
	return j.finish(id, state, encoded)
}

// A new HTTP request may start another scan just as startup waiters wake.
// Wait for the current queue without reusing a WaitGroup across that boundary.
func (j *Jobs) Wait() {
	j.mu.Lock()
	done := j.drained
	j.mu.Unlock()
	if done != nil {
		<-done
	}
}

const HistoryPageSize = 50

// HistoryWindow selects either a numbered page or the records before a job.
// The zero value selects the most recent jobs.
type HistoryWindow struct {
	Page   int
	Before int64
}

// History counts and reads one page in the same snapshot, even during a new scan.
func (j *Jobs) History(ctx context.Context, window HistoryWindow) ([]Job, int, error) {
	tx, err := j.reads.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	var total int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM scan_jobs").Scan(&total); err != nil {
		return nil, 0, err
	}
	jobs := []Job{}
	var report []byte
	err = j.readPage(ctx, tx, window, "report", &report, func(status jobStatus) error {
		job := Job{jobStatus: status}
		if err := json.Unmarshal(report, &job.Report); err != nil {
			return err
		}
		jobs = append(jobs, job)
		return nil
	})
	return jobs, total, err
}

// RecentSummaries keeps potentially large lists of file errors out of dashboard polls.
func (j *Jobs) RecentSummaries(ctx context.Context) ([]JobSummary, error) {
	jobs := []JobSummary{}
	var issues int
	err := j.readPage(ctx, j.reads, HistoryWindow{}, "COALESCE(json_array_length(report,'$.errors'),0)", &issues, func(status jobStatus) error {
		jobs = append(jobs, JobSummary{jobStatus: status, Issues: issues})
		return nil
	})
	if live := j.image.Load(); err == nil && live != nil {
		// A backfill can outlive more than one page of incremental scans.
		for i, job := range jobs {
			if job.ID == live.id {
				copy(jobs[1:i+1], jobs[:i])
				jobs[0] = job
				return jobs, nil
			}
		}
		p := live.read()
		row := JobSummary{jobStatus: jobStatus{Scope: live.scope, ID: live.id, Started: live.started, State: "running", Progress: &p}}
		jobs = append([]JobSummary{row}, jobs[:min(len(jobs), HistoryPageSize-1)]...)
	}
	return jobs, err
}

type jobReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (j *Jobs) progress(id int64, state string) *Progress {
	if state != "running" {
		return nil
	}
	if image := j.image.Load(); image != nil && image.id == id {
		p := image.read()
		return &p
	}
	if phase, ok := j.waiting.Load(id); ok {
		return &Progress{Phase: phase.(string)}
	}
	return j.live.snapshot(id)
}

// Status reads one job by primary key, or the latest one when id is zero.
// Keep file errors out of status responses even when the report is large.
func (j *Jobs) Status(ctx context.Context, id int64) (*Status, error) {
	query := `SELECT id,state,kind,coalesce(json_extract(report,'$.books'),0),
 coalesce(json_extract(report,'$.opened'),0),coalesce(json_extract(report,'$.openReasons.unindexed'),0)
 FROM scan_jobs`
	var args []any
	if id != 0 {
		query += " WHERE id=?"
		args = append(args, id)
	} else {
		query += " ORDER BY id DESC LIMIT 1"
	}
	var s Status
	err := j.reads.QueryRowContext(ctx, query, args...).Scan(&s.ID, &s.State, &s.Kind, &s.Books, &s.Opened, &s.Unindexed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if id != 0 {
		s.Progress = j.progress(s.ID, s.State)
		return &s, nil
	}
	// An older job may still be running after the newest job finishes.
	s.Running = make(map[int64]*Progress, 2)
	j.waiting.Range(func(id, phase any) bool { s.Running[id.(int64)] = &Progress{Phase: phase.(string)}; return true })
	if active := j.active.Load(); active != 0 && (active != s.ID || s.State == "running") {
		s.ScanRunning = true
		if _, waiting := s.Running[active]; !waiting {
			s.Running[active] = j.live.snapshot(active)
		}
	}
	if image := j.image.Load(); image != nil {
		p := image.read()
		s.Running[image.id] = &p
	}
	// A transition can fall between the SQL read and the live snapshot.
	// Match the latest row: running with no progress is represented by null.
	if s.State != "running" {
		delete(s.Running, s.ID)
	} else if progress, ok := s.Running[s.ID]; ok {
		s.Progress = progress
	} else {
		s.Running[s.ID] = nil
	}
	return &s, nil
}

func (j *Jobs) readPage(ctx context.Context, db jobReader, window HistoryWindow, column string, dest any, add func(jobStatus) error) error {
	query := "SELECT id,state,started,finished,library_id,library_name,kind,directory," + column + " FROM scan_jobs"
	var args []any
	if window.Before > 0 {
		query += " WHERE id < ?"
		args = append(args, window.Before)
	}
	query += " ORDER BY id DESC LIMIT ? OFFSET ?"
	args = append(args, HistoryPageSize, int64(max(0, window.Page-1))*HistoryPageSize)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var job jobStatus
		if err := rows.Scan(&job.ID, &job.State, &job.Started, &job.Finished, &job.LibraryID, &job.LibraryName, &job.Kind, &job.Directory, dest); err != nil {
			return err
		}
		job.Progress = j.progress(job.ID, job.State)
		if err := add(job); err != nil {
			return err
		}
	}
	return rows.Err()
}
