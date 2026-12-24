package main

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
)

// Schedule describes when "normal working hours" are.
type Schedule struct {
	Loc      *time.Location
	Start    time.Duration // offset from local midnight, e.g. 8h30m
	End      time.Duration // offset from local midnight, e.g. 18h
	Days     map[time.Weekday]bool
	Holidays map[string]bool // "2006-01-02" in Loc
	MinGap   time.Duration   // min spacing between rewritten commits
	MaxGap   time.Duration   // max spacing between rewritten commits
	rng      *rand.Rand
}

func clockOf(t time.Time) time.Duration {
	h, m, s := t.Clock()
	return time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(s)*time.Second
}

// at returns the instant the clock shows c on t's day. Adding c to midnight
// would be an hour off on days with a DST change.
func at(t time.Time, c time.Duration) time.Time {
	y, mo, d := t.Date()
	return time.Date(y, mo, d, 0, 0, int(c/time.Second), 0, t.Location())
}

func (s *Schedule) workday(t time.Time) bool {
	t = t.In(s.Loc)
	return s.Days[t.Weekday()] && !s.Holidays[t.Format("2006-01-02")]
}

// InHours reports whether t falls inside working hours.
func (s *Schedule) InHours(t time.Time) bool {
	t = t.In(s.Loc)
	c := clockOf(t)
	return s.workday(t) && c >= s.Start && c < s.End
}

func (s *Schedule) jitter() time.Duration {
	span := s.MaxGap - s.MinGap
	if span <= 0 {
		return s.MinGap
	}
	return s.MinGap + time.Duration(s.rng.Int64N(int64(span)))
}

// PrevOpen returns the latest instant <= t that is inside working hours.
func (s *Schedule) PrevOpen(t time.Time) time.Time {
	t = t.In(s.Loc)
	for i := 0; i < 400; i++ {
		if s.workday(t) {
			c := clockOf(t)
			if c >= s.End {
				return at(t, s.End-time.Second)
			}
			if c >= s.Start {
				return t
			}
		}
		t = at(t, -time.Second) // 23:59:59 the day before
	}
	panic("no working hours found within 400 days; check --days/--holidays")
}

// Plan maps original commit times (oldest first) to new ones, working
// backwards from deadline (the moment you're about to push).
//
// Rules:
//   - a commit made inside working hours, before the deadline, keeps its time
//     as long as that keeps the order intact;
//   - every other commit is placed a random gap before the next one, skipping
//     back over evenings, weekends and holidays;
//   - output is strictly increasing, after floor and before deadline.
func (s *Schedule) Plan(orig []time.Time, floor, deadline time.Time) ([]time.Time, error) {
	out := make([]time.Time, len(orig))
	next := deadline
	for i := len(orig) - 1; i >= 0; i-- {
		o := orig[i]
		cand := o
		if !(s.InHours(o) && o.Before(next) && o.After(floor)) {
			cand = next.Add(-s.jitter())
			for !s.InHours(cand) {
				// Landed in the evening/weekend: jump back to the previous
				// closing time, then step a bit further so it isn't 17:59:59.
				cand = s.PrevOpen(cand).Add(-s.jitter())
			}
			cand = cand.Truncate(time.Second)
		}
		if !cand.After(floor) {
			return nil, fmt.Errorf("not enough working time between %s and %s for %d commits; use a later --by or a smaller --min-gap",
				floor.In(s.Loc).Format("Mon 02 Jan 15:04"), deadline.In(s.Loc).Format("Mon 02 Jan 15:04"), len(orig))
		}
		out[i] = cand.In(s.Loc)
		next = cand
	}
	return out, nil
}

// parseBy accepts "now", "HH:MM" (the next time the clock shows that) or
// "YYYY-MM-DD HH:MM".
func parseBy(v string, now time.Time, loc *time.Location) (time.Time, error) {
	if v == "now" {
		return now, nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04", v, loc); err == nil {
		return t, nil
	}
	c, err := parseClock(v)
	if err != nil {
		return time.Time{}, fmt.Errorf("bad --by %q: want now, HH:MM or YYYY-MM-DD HH:MM", v)
	}
	n := now.In(loc)
	t := at(n, c)
	if t.Before(n) {
		t = at(n.AddDate(0, 0, 1), c)
	}
	return t, nil
}

func parseClock(v string) (time.Duration, error) {
	t, err := time.Parse("15:04", v)
	if err != nil {
		return 0, fmt.Errorf("bad time %q, want HH:MM", v)
	}
	return clockOf(t), nil
}

var weekdays = map[string]time.Weekday{
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday,
}

// parseDays accepts "mon-fri", "mon,tue,thu" or a mix like "mon-wed,fri".
func parseDays(v string) (map[time.Weekday]bool, error) {
	days := map[time.Weekday]bool{}
	for _, part := range strings.Split(strings.ToLower(v), ",") {
		part = strings.TrimSpace(part)
		if from, to, ok := strings.Cut(part, "-"); ok {
			a, okA := weekdays[from]
			b, okB := weekdays[to]
			if !okA || !okB {
				return nil, fmt.Errorf("bad day range %q", part)
			}
			for d := a; ; d = (d + 1) % 7 {
				days[d] = true
				if d == b {
					break
				}
			}
			continue
		}
		d, ok := weekdays[part]
		if !ok {
			return nil, fmt.Errorf("bad day %q", part)
		}
		days[d] = true
	}
	return days, nil
}

func parseHolidays(v string) (map[string]bool, error) {
	h := map[string]bool{}
	if strings.TrimSpace(v) == "" {
		return h, nil
	}
	for _, d := range strings.Split(v, ",") {
		d = strings.TrimSpace(d)
		if _, err := time.Parse("2006-01-02", d); err != nil {
			return nil, fmt.Errorf("bad holiday %q, want YYYY-MM-DD", d)
		}
		h[d] = true
	}
	return h, nil
}
