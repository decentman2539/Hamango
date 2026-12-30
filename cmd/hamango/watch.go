package main

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/scan"
)

// One subscription per library. The scheduler owns registrations; the
// filesystem observer and the job completion callback can both add changes.
type libraryWatch struct {
	source   catalog.Source
	cancel   context.CancelFunc
	done     chan struct{}
	mu       sync.Mutex
	pending  scan.ChangeBatch
	fallback bool
}

func (w *libraryWatch) mark(name string) {
	w.mu.Lock()
	w.pending.Add(name)
	w.mu.Unlock()
}

type watchSet map[string]*libraryWatch

func (active watchSet) stop(id string) {
	w := active[id]
	w.cancel()
	<-w.done
	delete(active, id)
}

func (active watchSet) sync(ctx context.Context, sources []catalog.Source, watch func(context.Context, *libraryWatch)) {
	wanted := make(map[string]catalog.Source, len(sources))
	for _, s := range sources {
		wanted[s.ID] = s
	}
	for id, w := range active {
		s, ok := wanted[id]
		select {
		case <-w.done:
			active.stop(id)
		default:
			if !ok || s.Path != w.source.Path {
				active.stop(id)
			} else if s.Name != w.source.Name {
				// Labels are not watch identities. Keep the subscription,
				// its baseline and any pending changes across a rename.
				w.mu.Lock()
				w.source.Name = s.Name
				w.mu.Unlock()
			}
		}
	}
	for _, source := range sources {
		if active[source.ID] != nil {
			continue
		}
		child, cancel := context.WithCancel(ctx)
		w := &libraryWatch{source: source, cancel: cancel, done: make(chan struct{}), fallback: true}
		active[source.ID] = w
		go func() { defer close(w.done); watch(child, w) }()
	}
}

func scopeFor(s catalog.Source) scan.Scope { return scan.Scope{LibraryID: s.ID, LibraryName: s.Name} }

func (w *libraryWatch) observe(ctx context.Context, lib *catalog.Library, jobs *scan.Jobs, live bool) {
	var submit func([]string) error
	if live {
		submit = func(names []string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			return w.start(lib, jobs, names, false)
		}
	}
	// A remote writer may not generate local events. On such mounts
	// keep explicit live watching, but never rely on it to skip a deadline.
	for ctx.Err() == nil {
		start := time.Now()
		reliable := scan.ReliableNotifications(w.source.Path)
		if live || reliable {
			changed := func(name string) {
				// Live watchers already retain the batch until accepted.
				// Only unresolved failures belong to the next deadline.
				if name != "." {
					if !live {
						w.mark(name)
					}
					return
				}
				w.mu.Lock()
				w.fallback = !scan.ReliableNotifications(w.source.Path)
				if !live {
					w.pending.Reconcile()
				}
				w.mu.Unlock()
			}
			err := scan.WatchLibrary(ctx, w.source.Path, live, submit, changed)
			if ctx.Err() != nil {
				return
			}
			w.mu.Lock()
			w.fallback = true
			w.mu.Unlock()
			obs.Event(ctx, "scan.watch", start, err, slog.String("library_id", w.source.ID))
		}
		// Do not reinstall an entire watch tree every second after an
		// inotify limit or an overflow. Deadlines can still reconcile.
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

// Both observers submit under w.mu. The completion callback runs after
// reconciliation so a successful live fallback does not schedule another.
func (w *libraryWatch) start(lib *catalog.Library, jobs *scan.Jobs, names []string, scheduled bool) error {
	scope := scopeFor(w.source)
	job := scan.ChangeJob{Scheduled: scheduled, Done: func(report scan.Report, err error, fallback bool) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if fallback {
			// A failed live batch expanded to the whole library. Only
			// unresolved failures from this baseline still need a retry.
			w.pending.Covered([]string{"."})
		}
		if errors.Is(err, context.Canceled) {
			return
		}
		if err != nil || report.WalkFailed {
			w.pending.Reconcile()
		} else {
			w.pending.Add(report.RetryPaths...)
		}
	}}
	if len(names) != 1 || names[0] != "." {
		job.Run = func(ctx context.Context, update func(scan.Progress)) (scan.Report, error) {
			return lib.ScanChanges(ctx, scope.LibraryID, update, names)
		}
	}
	started := time.Now()
	_, err := jobs.StartChanges(scope, job)
	if !scheduled {
		if err == nil {
			w.pending.Covered(names)
		} else if !errors.Is(err, scan.ErrBusy) && !errors.Is(err, context.Canceled) {
			// No job row exists for a rejected batch. The watcher retains
			// it for retry, so report the cause through the bounded logger.
			obs.Event(context.Background(), "scan.watch", started, err, slog.String("stage", "submit"), slog.String("library_id", scope.LibraryID))
		}
	}
	return err
}

// Detach a batch only once the exclusive job has been accepted. Events
// arriving while the job runs belong to the next deadline.
func (w *libraryWatch) submit(ctx context.Context, lib *catalog.Library, jobs *scan.Jobs) bool {
	if ctx.Err() != nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	start := time.Now()
	scope := scopeFor(w.source)
	if w.fallback {
		w.pending.Reconcile()
	}
	idle := true
	err := w.pending.Submit(func(names []string) error {
		idle = false
		return w.start(lib, jobs, names, true)
	})
	if err != nil {
		if !errors.Is(err, scan.ErrBusy) {
			obs.Event(ctx, "scan.schedule_start", start, err, slog.String("library_id", scope.LibraryID))
		}
		return false
	}
	if idle {
		obs.Measure(ctx, "scan.schedule_idle", start, nil, slog.String("library_id", scope.LibraryID))
	} else {
		obs.Measure(ctx, "scan.schedule_start", start, nil, slog.String("library_id", scope.LibraryID), slog.Bool("fallback", w.fallback))
	}
	return true
}

func runScanSchedule(ctx context.Context, lib *catalog.Library, jobs *scan.Jobs, ticks <-chan time.Time, live bool) {
	active := watchSet{}
	defer func() {
		for id := range active {
			active.stop(id)
		}
	}()
	var schedule scan.Schedule
	observe := func(ctx context.Context, w *libraryWatch) { w.observe(ctx, lib, jobs, live) }
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case now, ok := <-ticks:
			if !ok {
				return
			}
			start := time.Now()
			plan, err := lib.ScanSchedule()
			var sources []catalog.Source
			if err == nil && (live || plan.Enabled()) {
				sources, err = lib.Sources()
			}
			if err != nil {
				obs.Event(ctx, "scan.schedule_read", start, err)
				continue
			}
			active.sync(ctx, sources, observe)
			targets := make([]scan.Scope, 0, len(sources))
			for _, s := range sources {
				targets = append(targets, scopeFor(s))
			}
			schedule.Check(now, plan, targets, func(scope scan.Scope) bool { return active[scope.LibraryID].submit(ctx, lib, jobs) })
		}
	}
}
