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
			if !ok || s.Path != w.source.Path || s.Name != w.source.Name {
				active.stop(id)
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
	scope := scopeFor(w.source)
	var submit func([]string) error
	if live {
		submit = func(names []string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(names) == 1 && names[0] == "." {
				_, err := jobs.StartReconcile(scope)
				return err
			}
			_, err := jobs.StartChanges(scope, false, func(update func(scan.Progress)) (scan.Report, error) {
				return lib.ScanChanges(scope.LibraryID, update, names)
			})
			return err
		}
	}
	// A remote writer may not generate local events. On such mounts
	// keep explicit live watching, but never rely on it to skip a deadline.
	for ctx.Err() == nil {
		start := time.Now()
		reliable := scan.ReliableNotifications(w.source.Path)
		if live || reliable {
			changed := func(name string) {
				w.mu.Lock()
				if name == "." {
					w.fallback = !scan.ReliableNotifications(w.source.Path)
				}
				w.pending.Add(name)
				w.mu.Unlock()
			}
			err := scan.WatchLibrary(ctx, w.source.Path, live, submit, changed)
			if ctx.Err() != nil {
				return
			}
			w.mu.Lock()
			w.fallback = true
			w.mu.Unlock()
			obs.Event(ctx, "scan.watch", start, err, slog.String("library_id", scope.LibraryID))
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
		_, err := jobs.StartChanges(scope, true, func(update func(scan.Progress)) (scan.Report, error) {
			var report scan.Report
			var err error
			if len(names) == 1 && names[0] == "." {
				report, err = lib.ScanLibraryWithProgress(scope.LibraryID, false, update)
			} else {
				report, err = lib.ScanChanges(scope.LibraryID, update, names)
			}
			if err != nil || report.WalkFailed {
				w.mark(".")
			} else {
				for _, name := range report.RetryPaths {
					w.mark(name)
				}
			}
			return report, err
		})
		return err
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
