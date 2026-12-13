package scan

import (
	"testing"
	"time"
)

func TestScheduleRetriesBusyScans(t *testing.T) {
	var schedule Schedule
	now := time.Unix(0, 0)
	targets := []ScheduledLibrary{{Scope: Scope{LibraryID: "A000000000001"}, Interval: time.Hour}, {Scope: Scope{LibraryID: "B000000000002"}}}
	var attempts int
	submit := func(scope Scope) bool {
		if scope.LibraryID != "A000000000001" {
			t.Fatalf("unexpected library %s", scope.LibraryID)
		}
		attempts++
		return attempts > 1
	}
	schedule.Check(now, targets, submit)
	schedule.Check(now.Add(time.Hour-time.Second), targets, submit)
	if attempts != 0 {
		t.Fatalf("early scan: %d", attempts)
	}
	schedule.Check(now.Add(time.Hour), targets, submit)
	schedule.Check(now.Add(time.Hour+time.Second), targets, submit)
	schedule.Check(now.Add(time.Hour+2*time.Second), targets, submit)
	if attempts != 2 {
		t.Fatalf("expected busy attempt and one retry, got %d", attempts)
	}
	schedule.Check(now.Add(2*time.Hour), nil, submit)
	schedule.Check(now.Add(3*time.Hour), targets, submit)
	if attempts != 2 {
		t.Fatalf("removed schedule survived: %d", attempts)
	}
}
