package scan

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

var ErrPlan = errors.New("无效的扫描计划")

// Weekdays stores selected ISO weekdays followed by zeros. Keep plans comparable
// so that reloading unchanged library settings preserves the next deadline.
type Weekdays [7]int

type Plan struct {
	Mode     string
	Minutes  int
	Time     string
	Weekdays Weekdays
	Day      int
	Week     int // Occurrence within a month (1–5, or -1 for last).
	Weekday  int // ISO weekday for monthly schedules.
}

func (p Plan) Enabled() bool { return p.Mode != "" && p.Mode != "off" }

func (p Plan) Valid() bool {
	switch p.Mode {
	case "", "off":
		return p == (Plan{Mode: p.Mode})
	case "interval":
		return p.Minutes >= 1 && p.Minutes <= 525600 && p == (Plan{Mode: p.Mode, Minutes: p.Minutes})
	case "daily", "weekly", "monthly":
		if p.Minutes != 0 || len(p.Time) != 5 {
			return false
		}
		if _, err := time.Parse("15:04", p.Time); err != nil {
			return false
		}
	default:
		return false
	}
	if p.Mode == "monthly" {
		if p.Weekdays != (Weekdays{}) {
			return false
		}
		if p.Day != 0 {
			return p.Day >= 1 && p.Day <= 31 && p.Week == 0 && p.Weekday == 0
		}
		return (p.Week == -1 || p.Week >= 1 && p.Week <= 5) && p.Weekday >= 1 && p.Weekday <= 7
	}
	if p.Day != 0 || p.Week != 0 || p.Weekday != 0 {
		return false
	}
	if p.Mode == "daily" {
		return p.Weekdays == (Weekdays{})
	}
	for i, day := range p.Weekdays {
		if day == 0 {
			return i > 0 && !slices.ContainsFunc(p.Weekdays[i:], func(n int) bool { return n != 0 })
		}
		if day < 1 || day > 7 || slices.Contains(p.Weekdays[:i], day) {
			return false
		}
	}
	return true
}

type planJSON struct {
	Mode     string `json:"mode"`
	Minutes  int    `json:"minutes,omitempty"`
	Time     string `json:"time,omitempty"`
	Weekdays []int  `json:"weekdays,omitempty"`
	Day      int    `json:"day,omitempty"`
	Week     int    `json:"week,omitempty"`
	Weekday  int    `json:"weekday,omitempty"`
}

func (p Plan) MarshalJSON() ([]byte, error) {
	if !p.Valid() {
		return nil, ErrPlan
	}
	if p.Mode == "" {
		p.Mode = "off"
	}
	days := p.Weekdays[:]
	if n := slices.Index(days, 0); n >= 0 {
		days = days[:n]
	}
	return json.Marshal(planJSON{
		Mode: p.Mode, Minutes: p.Minutes, Time: p.Time, Weekdays: days,
		Day: p.Day, Week: p.Week, Weekday: p.Weekday,
	})
}

// Decode only the exact fields of one mode. A stale editor must not silently
// disable a plan by submitting a missing, ambiguous or obsolete field.
func (p *Plan) UnmarshalJSON(data []byte) error {
	var v planJSON
	fields := map[string]any{
		"mode": &v.Mode, "minutes": &v.Minutes, "time": &v.Time, "weekdays": &v.Weekdays,
		"day": &v.Day, "week": &v.Week, "weekday": &v.Weekday,
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return ErrPlan
	}
	for d.More() {
		tok, err := d.Token()
		name, _ := tok.(string)
		target := fields[name]
		if err != nil || target == nil || d.Decode(target) != nil {
			return ErrPlan
		}
		delete(fields, name)
	}
	if _, err := d.Token(); err != nil {
		return ErrPlan
	}
	plan := Plan{Mode: v.Mode, Minutes: v.Minutes, Time: v.Time, Day: v.Day, Week: v.Week, Weekday: v.Weekday}
	if v.Mode == "" || len(v.Weekdays) > 7 || slices.Contains(v.Weekdays, 0) {
		return ErrPlan
	}
	slices.Sort(v.Weekdays)
	copy(plan.Weekdays[:], v.Weekdays)
	// Reject explicit zero, empty or null fields even when the rest is valid.
	if !plan.Valid() || fields["minutes"] == nil && v.Minutes == 0 ||
		fields["time"] == nil && v.Time == "" || fields["weekdays"] == nil && len(v.Weekdays) == 0 ||
		fields["day"] == nil && v.Day == 0 || fields["week"] == nil && v.Week == 0 ||
		fields["weekday"] == nil && v.Weekday == 0 {
		return ErrPlan
	}
	*p = plan
	return nil
}

// Calendar deadlines use local wall-clock coordinates. A skipped DST minute
// runs on the first later tick, and a repeated hour cannot trigger twice.
func wallMinute(now time.Time) time.Time {
	y, m, d := now.Date()
	return time.Date(y, m, d, now.Hour(), now.Minute(), 0, 0, time.UTC)
}

func (p Plan) next(now time.Time, first bool) time.Time {
	if p.Mode == "interval" {
		return now.Add(time.Duration(p.Minutes) * time.Minute)
	}
	clock, _ := time.Parse("15:04", p.Time)
	y, m, d := now.Date()
	at := time.Date(y, m, d, clock.Hour(), clock.Minute(), 0, 0, time.UTC)
	if at.Before(now) || !first && at.Equal(now) {
		at = at.AddDate(0, 0, 1)
	}
	for ; ; at = at.AddDate(0, 0, 1) {
		iso := (int(at.Weekday())+6)%7 + 1
		switch p.Mode {
		case "daily":
			return at
		case "weekly":
			if slices.Contains(p.Weekdays[:], iso) {
				return at
			}
		case "monthly":
			if p.Day != 0 {
				if at.Day() == p.Day || at.Day() < p.Day && at.AddDate(0, 0, 1).Day() == 1 {
					return at
				}
				continue
			}
			if iso != p.Weekday {
				continue
			}
			if (at.Day()-1)/7+1 == p.Week || p.Week == -1 && at.AddDate(0, 0, 7).Month() != at.Month() {
				return at
			}
		}
	}
}

// One deadline covers all libraries. While another job is running, remember
// which libraries already accepted this round, even if the list is reordered.
type Schedule struct {
	plan     Plan
	at       time.Time
	accepted map[string]bool
}

func (s *Schedule) Check(now time.Time, p Plan, libraries []Scope, submit func(Scope) bool) {
	if !p.Enabled() || !p.Valid() {
		*s = Schedule{}
		return
	}
	if p.Mode != "interval" {
		now = wallMinute(now)
	}
	if s.plan != p {
		*s = Schedule{plan: p, at: p.next(now, true)}
	}
	if now.Before(s.at) && s.accepted == nil {
		return
	}
	if s.accepted == nil {
		s.accepted = make(map[string]bool, len(libraries))
	}
	for _, scope := range libraries {
		if s.accepted[scope.LibraryID] {
			continue
		}
		if !submit(scope) {
			return
		}
		s.accepted[scope.LibraryID] = true
	}
	s.at = p.next(now, false)
	s.accepted = nil
}
