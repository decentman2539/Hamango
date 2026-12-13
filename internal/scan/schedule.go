package scan

import "time"

// ScheduledLibrary is a library's current scan configuration.
type ScheduledLibrary struct {
	Scope    Scope
	Interval time.Duration
}

type deadline struct {
	interval time.Duration
	at       time.Time
}

// Schedule tracks deadlines for a single scheduler goroutine. Its zero value is ready to use.
type Schedule struct {
	deadlines map[string]deadline
}

// Check reconciles current settings and submits due scans. A rejected submission stays due.
func (s *Schedule) Check(now time.Time, libraries []ScheduledLibrary, submit func(Scope) bool) {
	next := make(map[string]deadline, len(libraries))
	for _, library := range libraries {
		if library.Interval <= 0 {
			continue
		}
		id := library.Scope.LibraryID
		due := s.deadlines[id]
		if due.interval != library.Interval {
			due = deadline{interval: library.Interval, at: now.Add(library.Interval)}
		} else if !now.Before(due.at) && submit(library.Scope) {
			due.at = now.Add(library.Interval)
		}
		next[id] = due
	}
	s.deadlines = next
}
