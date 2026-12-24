package main

import (
	"math/rand/v2"
	"testing"
	"time"
)

func testSchedule(t *testing.T, days string) *Schedule {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Zurich")
	if err != nil {
		t.Fatal(err)
	}
	d, err := parseDays(days)
	if err != nil {
		t.Fatal(err)
	}
	return &Schedule{Loc: loc, Start: 8*time.Hour + 30*time.Minute, End: 18 * time.Hour, Days: d,
		MinGap: 6 * time.Minute, MaxGap: 27 * time.Minute, rng: rand.New(rand.NewPCG(1, 2))}
}

func TestPlanInvariants(t *testing.T) {
	s := testSchedule(t, "mon-fri")
	s.Holidays = map[string]bool{"2026-03-06": true}
	floor := time.Date(2026, 3, 1, 0, 0, 0, 0, s.Loc)
	deadline := time.Date(2026, 3, 9, 8, 40, 0, 0, s.Loc) // Monday morning
	kept := time.Date(2026, 3, 4, 11, 0, 0, 0, s.Loc)
	orig := []time.Time{kept}
	for i := range 20 {
		orig = append(orig, time.Date(2026, 3, 7, 20, i, 0, 0, s.Loc)) // Saturday night
	}
	for seed := range uint64(50) {
		s.rng = rand.New(rand.NewPCG(seed, 0))
		got, err := s.Plan(orig, floor, deadline)
		if err != nil {
			t.Fatal(err)
		}
		if !got[0].Equal(kept) {
			t.Fatalf("commit inside working hours moved to %s", got[0])
		}
		prev := floor
		for _, g := range got {
			if !s.InHours(g) || !g.After(prev) || !g.Before(deadline) {
				t.Fatalf("seed %d: bad time %s after %s", seed, g, prev)
			}
			prev = g
		}
	}
}

func TestPlanNotEnoughTime(t *testing.T) {
	s := testSchedule(t, "mon-fri")
	floor := time.Date(2026, 3, 4, 9, 0, 0, 0, s.Loc)
	if _, err := s.Plan(make([]time.Time, 3), floor, floor.Add(5*time.Minute)); err == nil {
		t.Fatal("want an error")
	}
}

// The clock change on 2026-03-29 used to push closing time to 19:00, which is
// outside working hours, and planning never finished.
func TestPlanOnDSTChange(t *testing.T) {
	s := testSchedule(t, "sun")
	deadline := time.Date(2026, 3, 29, 21, 0, 0, 0, s.Loc)
	got, err := s.Plan([]time.Time{deadline.Add(-time.Hour)}, deadline.AddDate(0, 0, -2), deadline)
	if err != nil {
		t.Fatal(err)
	}
	if !s.InHours(got[0]) || got[0].Day() != 29 {
		t.Fatalf("got %s", got[0])
	}
}

func TestParseBy(t *testing.T) {
	now := time.Date(2026, 3, 28, 12, 0, 0, 0, testSchedule(t, "mon").Loc)
	for in, want := range map[string]string{
		"now": "2026-03-28 12:00", "13:00": "2026-03-28 13:00",
		"09:00": "2026-03-29 09:00", "2026-04-01 10:00": "2026-04-01 10:00",
	} {
		got, err := parseBy(in, now, now.Location())
		if err != nil || got.Format("2006-01-02 15:04") != want {
			t.Errorf("parseBy(%q) = %v, %v; want %s", in, got, err, want)
		}
	}
	if _, err := parseBy("tomorrow", now, now.Location()); err == nil {
		t.Error("want an error for nonsense")
	}
}

func TestParseDays(t *testing.T) {
	d, err := parseDays("fri-mon,wed")
	if err != nil || len(d) != 5 || d[time.Tuesday] || d[time.Thursday] {
		t.Fatalf("got %v, %v", d, err)
	}
	if _, err := parseDays("mon-xyz"); err == nil {
		t.Fatal("want an error")
	}
}
