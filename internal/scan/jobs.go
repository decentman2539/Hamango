package scan

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"sync"
	"time"
)

type Report struct {
	OpenReasons map[string]int `json:"openReasons,omitempty"`
	Directories int            `json:"directories,omitempty"`
	Books       int            `json:"books"`
	Opened      int            `json:"opened"`
	Errors      []string       `json:"errors"`
}

type Job struct {
	ID       int64  `json:"id"`
	State    string `json:"state"`
	Started  int64  `json:"started"`
	Finished int64  `json:"finished"`
	Report   Report `json:"report"`
}

type Jobs struct {
	db             *sql.DB
	refresh        func(retryFailed bool) (Report, error)
	mu             sync.Mutex
	active         int64
	retryRequested bool
	workers        sync.WaitGroup
}

func NewJobs(db *sql.DB, refresh func(retryFailed bool) (Report, error)) (*Jobs, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS scan_jobs(id INTEGER PRIMARY KEY,state TEXT NOT NULL,started INTEGER NOT NULL,finished INTEGER NOT NULL DEFAULT 0,report TEXT NOT NULL DEFAULT '{}')`)
	if err != nil {
		return nil, err
	}
	_, err = db.Exec("UPDATE scan_jobs SET state='interrupted',finished=? WHERE state='running'", time.Now().UnixMilli())
	return &Jobs{db: db, refresh: refresh}, err
}

func (j *Jobs) Start(retryFailed bool) (int64, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.active != 0 {
		if retryFailed {
			j.retryRequested = true
		}
		return j.active, nil
	}
	result, err := j.db.Exec("INSERT INTO scan_jobs(state,started) VALUES('running',?)", time.Now().UnixMilli())
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	j.active = id
	j.retryRequested = retryFailed
	j.workers.Add(1)
	go j.run(id, retryFailed)
	return id, nil
}

func (j *Jobs) run(id int64, retryFailed bool) {
	defer j.workers.Done()
	report, err := j.refresh(retryFailed)
	j.mu.Lock()
	if j.retryRequested && !retryFailed {
		j.mu.Unlock()
		first := report
		report, err = j.refresh(true)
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
	rows, err := j.db.QueryContext(ctx, "SELECT id,state,started,finished,report FROM scan_jobs ORDER BY id DESC LIMIT 50")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []Job{}
	for rows.Next() {
		var job Job
		var report string
		if err := rows.Scan(&job.ID, &job.State, &job.Started, &job.Finished, &report); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(report), &job.Report); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}
