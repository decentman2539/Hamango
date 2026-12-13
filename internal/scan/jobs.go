package scan

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

type Report struct {
	OpenReasons map[string]int `json:"openReasons,omitempty"`
	Directories int            `json:"directories,omitempty"`
	Books       int            `json:"books"`
	Opened      int            `json:"opened"`
	Errors      []string       `json:"errors"`
}

type Kind string

const (
	Scan     Kind = ""
	DeepScan Kind = "deep"
	Metadata Kind = "metadata"
	Analysis Kind = "analysis"
)

type Scope struct {
	Kind        Kind   `json:"kind,omitempty"`
	LibraryID   string `json:"libraryId,omitempty"`
	LibraryName string `json:"libraryName,omitempty"`
}

var ErrBusy = errors.New("已有扫描任务，请稍后重试")

type Progress struct {
	Phase       string `json:"phase"`
	LibraryName string `json:"libraryName,omitempty"`
	Processed   int    `json:"processed"`
	Total       int    `json:"total"`
}

type liveProgress struct {
	id       int64
	progress Progress
}

type Job struct {
	Progress *Progress `json:"progress,omitempty"`
	Scope
	ID       int64  `json:"id"`
	State    string `json:"state"`
	Started  int64  `json:"started"`
	Finished int64  `json:"finished"`
	Report   Report `json:"report"`
}

type Jobs struct {
	live            atomic.Pointer[liveProgress]
	db              *sql.DB
	refresh         func(libraryID string, retryFailed bool, update func(Progress)) (Report, error)
	maintenance     map[Kind]func(string) (Report, error)
	mu              sync.Mutex
	active          int64
	activeScope     Scope
	activeExclusive bool
	retryRequested  bool
	workers         sync.WaitGroup
}

func NewJobs(db *sql.DB, refresh func(libraryID string, retryFailed bool, update func(Progress)) (Report, error), maintenance ...map[Kind]func(string) (Report, error)) (*Jobs, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS scan_jobs(id INTEGER PRIMARY KEY,state TEXT NOT NULL,started INTEGER NOT NULL,finished INTEGER NOT NULL DEFAULT 0,report TEXT NOT NULL DEFAULT '{}')`)
	if err != nil {
		return nil, err
	}
	for _, column := range []struct{ name, definition string }{
		{"kind", "TEXT NOT NULL DEFAULT ''"}, {"library_id", "TEXT NOT NULL DEFAULT ''"}, {"library_name", "TEXT NOT NULL DEFAULT ''"},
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
	_, err = db.Exec("UPDATE scan_jobs SET state='interrupted',finished=? WHERE state='running'", time.Now().UnixMilli())
	jobs := &Jobs{db: db, refresh: refresh}
	if len(maintenance) > 0 {
		jobs.maintenance = maintenance[0]
	}
	return jobs, err
}

func (j *Jobs) Start(scope Scope, retryFailed bool) (int64, error) {
	return j.start(scope, retryFailed, false, nil)
}

// StartDirectories runs a directory batch and reconciles the full library if the batch fails.
func (j *Jobs) StartDirectories(scope Scope, scanBatch func() (Report, error)) (int64, error) {
	if scope.Kind != Scan || scope.LibraryID == "" || scanBatch == nil || j.refresh == nil {
		return 0, errors.New("无效的目录扫描任务")
	}
	return j.start(scope, false, true, scanBatch)
}

// StartReconcile requires a fresh scan because the active scan may have missed the change.
func (j *Jobs) StartReconcile(scope Scope) (int64, error) {
	if scope.Kind != Scan || scope.LibraryID == "" || j.refresh == nil {
		return 0, errors.New("无效的书库核对任务")
	}
	return j.start(scope, false, true, nil)
}

func (j *Jobs) start(scope Scope, retryFailed, exclusive bool, scanBatch func() (Report, error)) (int64, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if scope.Kind != Scan && j.maintenance[scope.Kind] == nil {
		return 0, errors.New("书库维护操作不可用")
	}
	if j.active != 0 {
		if j.activeExclusive || exclusive || j.activeScope.LibraryID != scope.LibraryID || j.activeScope.Kind != scope.Kind {
			return 0, ErrBusy
		}
		if retryFailed {
			j.retryRequested = true
		}
		return j.active, nil
	}
	result, err := j.db.Exec("INSERT INTO scan_jobs(state,started,library_id,library_name,kind) VALUES('running',?,?,?,?)", time.Now().UnixMilli(), scope.LibraryID, scope.LibraryName, scope.Kind)
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	j.active = id
	j.activeScope = scope
	j.activeExclusive = exclusive
	j.retryRequested = retryFailed
	j.workers.Add(1)
	go j.run(id, scope, retryFailed, scanBatch)
	return id, nil
}

func (j *Jobs) run(id int64, scope Scope, retryFailed bool, scanBatch func() (Report, error)) {
	defer j.workers.Done()
	update := func(progress Progress) { j.live.Store(&liveProgress{id, progress}) }
	var report Report
	var err error
	if scanBatch != nil {
		report, err = scanBatch()
		if err != nil {
			report, err = j.refresh(scope.LibraryID, false, update)
		}
	} else if scope.Kind == Scan {
		report, err = j.refresh(scope.LibraryID, retryFailed, update)
	} else {
		report, err = j.maintenance[scope.Kind](scope.LibraryID)
	}
	j.mu.Lock()
	if scope.Kind == Scan && j.retryRequested && !retryFailed {
		j.mu.Unlock()
		first := report
		report, err = j.refresh(scope.LibraryID, true, update)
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
	state, encoded := scanResult(report, err)
	if _, err = j.db.Exec("UPDATE scan_jobs SET state=?,finished=?,report=? WHERE id=?", state, time.Now().UnixMilli(), string(encoded), id); err != nil {
		log.Printf("cannot save scan job %d: %v", id, err)
	}
	j.live.Store(nil)
	j.active = 0
}

func scanResult(report Report, err error) (string, []byte) {
	state := "done"
	if err != nil {
		state = "failed"
		report.Errors = append(report.Errors, err.Error())
	} else if len(report.Errors) > 0 {
		state = "warning"
	}
	encoded, _ := json.Marshal(report)
	return state, encoded
}

func (j *Jobs) RecordStartup(started time.Time, report Report) error {
	state, encoded := scanResult(report, nil)
	_, err := j.db.Exec("INSERT INTO scan_jobs(state,started,finished,report) VALUES(?,?,?,?)", state, started.UnixMilli(), time.Now().UnixMilli(), string(encoded))
	return err
}

func (j *Jobs) Wait() { j.workers.Wait() }

func (j *Jobs) Recent(ctx context.Context) ([]Job, error) {
	rows, err := j.db.QueryContext(ctx, "SELECT id,state,started,finished,report,library_id,library_name,kind FROM scan_jobs ORDER BY id DESC LIMIT 50")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []Job{}
	for rows.Next() {
		var job Job
		var report string
		if err := rows.Scan(&job.ID, &job.State, &job.Started, &job.Finished, &report, &job.LibraryID, &job.LibraryName, &job.Kind); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(report), &job.Report); err != nil {
			return nil, err
		}
		if live := j.live.Load(); job.State == "running" && live != nil && live.id == job.ID {
			job.Progress = &live.progress
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}
