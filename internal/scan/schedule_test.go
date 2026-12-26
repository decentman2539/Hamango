package scan

import (
	"encoding/json"
	"testing"
	"time"
)

func TestScheduleRetriesBusyScans(t *testing.T) {
	var schedule Schedule
	now := time.Unix(0, 0)
	plan := Plan{Mode: "interval", Minutes: 60}
	targets := []Scope{{LibraryID: "A0000001"}, {LibraryID: "B0000002"}}
	var attempts int
	submit := func(scope Scope) bool {
		if attempts == 0 && scope.LibraryID != "A0000001" || attempts > 0 && scope.LibraryID != "B0000002" {
			t.Fatalf("unexpected library %s", scope.LibraryID)
		}
		attempts++
		return attempts != 2
	}
	schedule.Check(now, plan, targets, submit)
	schedule.Check(now.Add(time.Hour-time.Second), plan, targets, submit)
	if attempts != 0 {
		t.Fatalf("early scan: %d", attempts)
	}
	schedule.Check(now.Add(time.Hour), plan, targets, submit)
	schedule.Check(now.Add(time.Hour+time.Second), plan, targets, submit)
	schedule.Check(now.Add(time.Hour+2*time.Second), plan, targets, submit)
	if attempts != 3 {
		t.Fatalf("expected busy attempt and one retry, got %d", attempts)
	}
	schedule.Check(now.Add(2*time.Hour), Plan{}, targets, submit)
	schedule.Check(now.Add(3*time.Hour), plan, targets, submit)
	if attempts != 3 {
		t.Fatalf("removed schedule survived: %d", attempts)
	}
}

func TestCalendarSchedule(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*3600)
	for _, tc := range []struct {
		plan  Plan
		dates []string
		want  []bool
	}{
		{Plan{Mode: "daily", Time: "06:30"}, []string{"2026-01-01 06:30:44", "2026-01-01 06:30:50", "2026-01-01 06:31:01", "2026-01-02 06:29:00", "2026-01-02 06:31:05"}, []bool{true, false, false, false, true}},
		{Plan{Mode: "weekly", Time: "23:49", Weekdays: Weekdays{1, 7}}, []string{"2026-01-02 23:49:00", "2026-01-04 23:49:00", "2026-01-05 23:49:00", "2026-01-06 23:49:00"}, []bool{false, true, true, false}},
		{Plan{Mode: "monthly", Day: 31, Time: "18:00"}, []string{"2024-02-28 18:00:00", "2024-02-29 18:00:00", "2024-03-30 18:00:00", "2024-03-31 18:00:00", "2024-04-30 18:00:00", "2025-02-28 18:00:00"}, []bool{false, true, false, true, true, true}},
		{
			Plan{Mode: "monthly", Week: 2, Weekday: 2, Time: "08:05"},
			[]string{"2026-12-01 08:05:00", "2026-12-08 08:04:59", "2026-12-08 08:05:00", "2026-12-08 08:05:30", "2027-01-05 08:05:00", "2027-01-12 08:05:00"},
			[]bool{false, false, true, false, false, true},
		},
		{
			Plan{Mode: "monthly", Week: -1, Weekday: 7, Time: "03:00"},
			[]string{"2026-12-20 03:00:00", "2026-12-27 03:00:00", "2027-01-24 03:00:00", "2027-01-31 03:00:00", "2027-02-28 03:00:00"},
			[]bool{false, true, false, true, true},
		},
		{
			Plan{Mode: "monthly", Week: 5, Weekday: 2, Time: "14:00"},
			[]string{"2026-12-29 14:00:00", "2027-01-31 14:00:00", "2027-02-28 14:00:00", "2027-03-30 13:59:59", "2027-03-30 14:00:00"},
			[]bool{true, false, false, false, true},
		},
	} {
		var s Schedule
		for i, d := range tc.dates {
			now, err := time.ParseInLocation("2006-01-02 15:04:05", d, zone)
			if err != nil {
				t.Fatal(err)
			}
			var count int
			s.Check(now, tc.plan, []Scope{{LibraryID: "a"}}, func(Scope) bool { count++; return true })
			if (count == 1) != tc.want[i] || count > 1 {
				t.Errorf("%s at %s: %d", tc.plan.Mode, d, count)
			}
		}
	}
}

func TestCalendarRetryAndReplacement(t *testing.T) {
	var s Schedule
	now := time.Date(2026, 1, 1, 14, 53, 17, 0, time.UTC)
	p := Plan{Mode: "daily", Time: "14:53"}
	libs := []Scope{{LibraryID: "a"}}
	attempts := 0
	submit := func(Scope) bool { attempts++; return attempts != 1 }
	s.Check(now, p, libs, submit)
	s.Check(now.Add(2*time.Minute), p, libs, submit)
	s.Check(now.Add(3*time.Minute), p, libs, submit)
	if attempts != 2 {
		t.Fatal("calendar retry", attempts)
	}
	p.Time = "14:57"
	s.Check(now.Add(4*time.Minute), p, libs, submit)
	if attempts != 3 {
		t.Fatal("plan change ignored", attempts)
	}
}

func TestScheduleDaylightChanges(t *testing.T) {
	standard := time.FixedZone("EST", -5*3600)
	summer := time.FixedZone("EDT", -4*3600)
	for _, test := range []struct {
		clock         string
		before, after time.Time
	}{
		// The spring jump skips 02:30. The first later tick catches it.
		{"02:30", time.Date(2026, 3, 8, 1, 59, 0, 0, standard), time.Date(2026, 3, 8, 3, 0, 0, 0, summer)},
		// The fall change repeats 01:30. The second occurrence is not due.
		{"01:30", time.Date(2026, 11, 1, 1, 30, 0, 0, summer), time.Date(2026, 11, 1, 1, 30, 0, 0, standard)},
	} {
		var s Schedule
		p := Plan{Mode: "daily", Time: test.clock}
		libs := []Scope{{LibraryID: "a"}}
		count := 0
		for _, tick := range []time.Time{test.before, test.after} {
			s.Check(tick, p, libs, func(Scope) bool { count++; return true })
		}
		if count != 1 {
			t.Fatalf("%s executed %d times", test.clock, count)
		}
	}
}

func TestPlanJSON(t *testing.T) {
	if got, err := json.Marshal(Plan{}); err != nil || string(got) != `{"mode":"off"}` {
		t.Fatal(string(got), err)
	}
	for _, s := range []string{
		`{}`,
		`null`,
		`{"scanHours":1}`,
		`{"mode":"off","day":0}`,
		`{"mode":"off","time":null}`,
		`{"mode":"off","mode":"off"}`,
		`{"mode":"interval","minutes":0}`,
		`{"mode":"interval","minutes":525601}`,
		`{"mode":"daily","time":"8:05"}`,
		`{"mode":"daily","time":"24:00"}`,
		`{"mode":"weekly","weekdays":[1,1],"time":"01:00"}`,
		`{"mode":"weekly","weekdays":[0],"time":"01:00"}`,
		`{"mode":"monthly","time":"08:11","day":32}`,
		`{"mode":"monthly","time":"08:11"}`,
		`{"mode":"monthly","time":"08:11","day":1,"week":1,"weekday":2}`,
		`{"mode":"monthly","time":"08:11","day":0,"week":1,"weekday":2}`,
		`{"mode":"monthly","time":"08:11","day":1,"weekday":null}`,
		`{"mode":"monthly","time":"08:11","day":1,"week":0}`,
		`{"mode":"monthly","time":"08:11","week":2}`,
		`{"mode":"monthly","time":"08:11","weekday":1}`,
		`{"mode":"monthly","time":"08:11","week":-2,"weekday":2}`,
		`{"mode":"monthly","time":"08:11","week":0,"weekday":2}`,
		`{"mode":"monthly","time":"08:11","week":6,"weekday":2}`,
		`{"mode":"monthly","time":"08:11","week":1,"weekday":0}`,
		`{"mode":"monthly","time":"08:11","week":1,"weekday":8}`,
		`{"mode":"monthly","time":"08:11","week":1,"weekday":1,"weekdays":[1]}`,
		`{"mode":"monthly","time":"08:11","week":1,"weekday":2,"week":3}`,
		`{"mode":"monthly","time":"08:11","week":1,"weekDay":1}`,
		`{"mode":"daily","time":"08:11","week":1,"weekday":2}`,
		`{"mode":"weekly","time":"08:11","weekdays":[1],"week":1}`,
	} {
		var p Plan
		if json.Unmarshal([]byte(s), &p) == nil {
			t.Errorf("accepted %s", s)
		}
	}
	for _, s := range []string{
		`{"mode":"off"}`,
		`{"mode":"interval","minutes":525600}`,
		`{"mode":"interval","minutes":1}`,
		`{"mode":"daily","time":"00:00"}`,
		`{"mode":"weekly","time":"23:59","weekdays":[1,3,7]}`,
		`{"mode":"monthly","time":"15:25","day":31}`,
		`{"mode":"monthly","time":"08:05","week":2,"weekday":2}`,
		`{"mode":"monthly","time":"03:00","week":-1,"weekday":7}`,
		`{"mode":"monthly","time":"23:59","week":5,"weekday":1}`,
	} {
		var p Plan
		if err := json.Unmarshal([]byte(s), &p); err != nil {
			t.Fatal(s, err)
		}
		if got, err := json.Marshal(p); err != nil || string(got) != s {
			t.Error(s, string(got), err)
		}
	}
}
