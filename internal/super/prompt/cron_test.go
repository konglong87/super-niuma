package prompt

import (
	"errors"
	"math/rand"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/konglong87/super-niuma/internal/super/control"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func mustCron(t *testing.T, expr string) Cron {
	t.Helper()
	c, err := ParseCron(expr)
	if err != nil {
		t.Fatalf("parse %q: %v", expr, err)
	}
	return c
}

func TestParseCronAcceptsStandardForms(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"* * * * *", "* * * * *"},
		{"*/5 * * * *", "*/5 * * * *"},
		{"0 9-17 * * 1-5", "0 9-17 * * 1-5"},
		{"0,30 8 1,15 * *", "0,30 8 1,15 * *"},
		{"5/15 * * * *", "5/15 * * * *"},
		{"1-5/2 * * * *", "1-5/2 * * * *"},
		{"0 0 * * 7", "0 0 * * 7"},
		{"0 0 * * 5-7", "0 0 * * 5-7"},
		{"  0 \t 0   * * *  ", "0 0 * * *"},
		{"59 23 31 12 6", "59 23 31 12 6"},
	} {
		c, err := ParseCron(tc.in)
		if err != nil || c.String() != tc.want {
			t.Errorf("%q -> %q, %v", tc.in, c.String(), err)
		}
	}
}

func TestParseCronRejectsMalformed(t *testing.T) {
	for _, in := range []string{
		"", "   ", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * 32 * *", "* * * 0 *",
		"* * * 13 *", "* * * * 8", "*/0 * * * *", "5-2 * * * *", "a * * * *", "1,,2 * * * *", ",1 * * * *", "1, * * * *",
		"-1 * * * *", "*/ * * * *", "1/ * * * *", "1- * * * *", "*-5 * * * *", "*/5/2 * * * *", "+1 * * * *", "1.5 * * * *",
		"@daily", "mon * * * *", "* * * jan *", "0 0 * * 0-8", "*/-1 * * * *", "0001 * * * *",
		strings.Repeat("*/5 ", 40) + "* * * * *",
	} {
		if _, err := ParseCron(in); !errors.Is(err, control.ErrInvalid) {
			t.Errorf("%q accepted: %v", in, err)
		}
	}
}

func at(loc *time.Location, y int, mo time.Month, d, h, mi int) time.Time {
	return time.Date(y, mo, d, h, mi, 0, 0, loc)
}

func TestLastPicksLatestSlotInInterval(t *testing.T) {
	utc := time.UTC
	c := mustCron(t, "*/10 * * * *")
	for _, tc := range []struct {
		after, upTo, want time.Time
		ok                bool
	}{
		{at(utc, 2026, 12, 1, 10, 3), at(utc, 2026, 12, 1, 10, 47), at(utc, 2026, 12, 1, 10, 40), true},
		{at(utc, 2026, 12, 1, 10, 3), at(utc, 2026, 12, 1, 10, 9), time.Time{}, false},
		// (after, upTo]: after itself is excluded, upTo itself is included.
		{at(utc, 2026, 12, 1, 10, 0), at(utc, 2026, 12, 1, 10, 10), at(utc, 2026, 12, 1, 10, 10), true},
		{at(utc, 2026, 12, 1, 10, 10), at(utc, 2026, 12, 1, 10, 19), time.Time{}, false},
		{at(utc, 2026, 12, 1, 10, 3), at(utc, 2026, 12, 1, 10, 3), time.Time{}, false},
		{at(utc, 2026, 12, 1, 10, 30), at(utc, 2026, 12, 1, 10, 3), time.Time{}, false},
	} {
		got, ok := c.Last(tc.after, tc.upTo)
		if ok != tc.ok || !got.Equal(tc.want) {
			t.Errorf("Last(%v, %v) = %v, %v; want %v, %v", tc.after, tc.upTo, got, ok, tc.want, tc.ok)
		}
	}
	// Several missed days: still only the latest slot.
	daily := mustCron(t, "30 9 * * *")
	got, ok := daily.Last(at(utc, 2026, 11, 1, 0, 0), at(utc, 2026, 12, 1, 8, 0))
	if !ok || !got.Equal(at(utc, 2026, 11, 30, 9, 30)) {
		t.Errorf("daily after a month: %v %v", got, ok)
	}
}

func TestLastDayOfMonthAndWeekdayRule(t *testing.T) {
	utc := time.UTC
	// 2026-12-01 is a Tuesday.
	for _, tc := range []struct {
		expr string
		want time.Time
	}{
		// Both restricted: either matches. The latest day before Dec 2 12:00 that is the 1st or a Monday is Dec 1.
		{"0 0 1 * 1", at(utc, 2026, 12, 1, 0, 0)},
		// Only Mondays or the 15th: latest is Monday Nov 30.
		{"0 0 15 * 1", at(utc, 2026, 11, 30, 0, 0)},
		// A star-led day-of-month with a restricted weekday must satisfy both: odd days that are Mondays.
		{"0 0 */2 * 1", at(utc, 2026, 11, 23, 0, 0)},
		// Weekday only; 7 is Sunday.
		{"0 0 * * 7", at(utc, 2026, 11, 29, 0, 0)},
		{"0 0 * * 0", at(utc, 2026, 11, 29, 0, 0)},
		{"0 0 * * 5-7", at(utc, 2026, 11, 29, 0, 0)},
		{"0 0 * * 5", at(utc, 2026, 11, 27, 0, 0)},
		// Month restriction.
		{"0 12 25 12 *", at(utc, 2025, 12, 25, 12, 0)},
	} {
		got, ok := mustCron(t, tc.expr).Last(at(utc, 2025, 1, 1, 0, 0), at(utc, 2026, 12, 2, 12, 0))
		if !ok || !got.Equal(tc.want) {
			t.Errorf("%s: %v %v want %v", tc.expr, got, ok, tc.want)
		}
	}
	// Feb 29 only exists in leap years.
	leap := mustCron(t, "0 0 29 2 *")
	got, ok := leap.Last(at(utc, 2020, 1, 1, 0, 0), at(utc, 2026, 12, 2, 0, 0))
	if !ok || !got.Equal(at(utc, 2024, 2, 29, 0, 0)) {
		t.Errorf("leap day: %v %v", got, ok)
	}
}

func TestLastUsesCallerLocation(t *testing.T) {
	tokyo := mustLoc(t, "Asia/Tokyo")
	c := mustCron(t, "0 9 * * *")
	upTo := at(time.UTC, 2026, 12, 1, 3, 0) // 12:00 in Tokyo
	after := at(time.UTC, 2026, 11, 30, 0, 0)
	inTokyo, ok := c.Last(after, upTo.In(tokyo))
	if !ok || !inTokyo.Equal(at(tokyo, 2026, 12, 1, 9, 0)) || !inTokyo.Equal(at(time.UTC, 2026, 12, 1, 0, 0)) {
		t.Fatalf("tokyo: %v %v", inTokyo, ok)
	}
	inUTC, ok := c.Last(after, upTo)
	if !ok || !inUTC.Equal(at(time.UTC, 2026, 11, 30, 9, 0)) {
		t.Fatalf("utc: %v %v", inUTC, ok)
	}
}

// Clocks in New York went forward 02:00 -> 03:00 on 2026-03-08 and back
// 02:00 -> 01:00 on 2026-11-01.
func TestLastAcrossClocksGoingForward(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	daily := mustCron(t, "30 2 * * *")
	// 02:30 does not exist on Mar 8: no slot that day, the previous one is Mar 7.
	got, ok := daily.Last(at(ny, 2026, 3, 6, 12, 0), at(ny, 2026, 3, 8, 12, 0))
	if !ok || !got.Equal(at(ny, 2026, 3, 7, 2, 30)) {
		t.Fatalf("skipped hour: %v %v", got, ok)
	}
	if got, ok = daily.Last(at(ny, 2026, 3, 7, 12, 0), at(ny, 2026, 3, 8, 12, 0)); ok {
		t.Fatalf("nonexistent 02:30 produced a slot: %v", got)
	}
	// The day after is normal again.
	got, ok = daily.Last(at(ny, 2026, 3, 8, 12, 0), at(ny, 2026, 3, 9, 12, 0))
	if !ok || !got.Equal(at(ny, 2026, 3, 9, 2, 30)) {
		t.Fatalf("day after: %v %v", got, ok)
	}
	// 03:00 exists (07:00Z) and is the first instant after the jump.
	three := mustCron(t, "0 3 * * *")
	got, ok = three.Last(at(ny, 2026, 3, 7, 12, 0), at(ny, 2026, 3, 8, 12, 0))
	if !ok || !got.Equal(at(time.UTC, 2026, 3, 8, 7, 0)) {
		t.Fatalf("03:00: %v %v", got, ok)
	}
	// Hourly across the jump: 01:00 EST, then 03:00 EDT, one real hour apart.
	hourly := mustCron(t, "0 * * * *")
	got, ok = hourly.Last(at(time.UTC, 2026, 3, 8, 6, 0), at(ny, 2026, 3, 8, 3, 30))
	if !ok || !got.Equal(at(time.UTC, 2026, 3, 8, 7, 0)) {
		t.Fatalf("hourly after jump: %v %v", got, ok)
	}
	got, ok = hourly.Last(at(time.UTC, 2026, 3, 8, 5, 0), at(ny, 2026, 3, 8, 1, 59))
	if !ok || !got.Equal(at(time.UTC, 2026, 3, 8, 6, 0)) {
		t.Fatalf("hourly before jump: %v %v", got, ok)
	}
}

func TestLastAcrossClocksGoingBack(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	// 01:30 happens twice on Nov 1; only the first (EDT, 05:30Z) is a slot.
	c := mustCron(t, "30 1 * * *")
	first := at(time.UTC, 2026, 11, 1, 5, 30)
	got, ok := c.Last(at(time.UTC, 2026, 10, 31, 12, 0), at(time.UTC, 2026, 11, 1, 6, 45).In(ny))
	if !ok || !got.Equal(first) {
		t.Fatalf("first 01:30: %v %v", got, ok)
	}
	// With the first one already fired, the repeat at 06:30Z is not a slot.
	if got, ok = c.Last(first, at(time.UTC, 2026, 11, 1, 6, 45).In(ny)); ok {
		t.Fatalf("repeated 01:30 fired twice: %v", got)
	}
	// Next day's slot is a real 25 hours later in wall-clock terms.
	got, ok = c.Last(first, at(ny, 2026, 11, 2, 2, 0))
	if !ok || !got.Equal(at(ny, 2026, 11, 2, 1, 30)) {
		t.Fatalf("next day: %v %v", got, ok)
	}
	// A slot after the repeated hour is unaffected: 02:00 EST is 07:00Z.
	two := mustCron(t, "0 2 * * *")
	got, ok = two.Last(at(time.UTC, 2026, 10, 31, 12, 0), at(ny, 2026, 11, 1, 12, 0))
	if !ok || !got.Equal(at(time.UTC, 2026, 11, 1, 7, 0)) {
		t.Fatalf("02:00: %v %v", got, ok)
	}
	// Hourly: 01:00 EDT (05:00Z) fires, the repeated 01:00 EST (06:00Z) does not.
	hourly := mustCron(t, "0 * * * *")
	got, ok = hourly.Last(at(time.UTC, 2026, 11, 1, 4, 30), at(time.UTC, 2026, 11, 1, 6, 30).In(ny))
	if !ok || !got.Equal(at(time.UTC, 2026, 11, 1, 5, 0)) {
		t.Fatalf("hourly in repeated hour: %v %v", got, ok)
	}
}

func TestLastSouthernHemisphereTransitions(t *testing.T) {
	syd := mustLoc(t, "Australia/Sydney")
	// Clocks go forward 02:00 -> 03:00 on 2026-10-04 and back 03:00 -> 02:00 on 2026-04-05.
	c := mustCron(t, "30 2 * * *")
	got, ok := c.Last(at(syd, 2026, 10, 3, 12, 0), at(syd, 2026, 10, 4, 12, 0))
	if ok {
		t.Fatalf("nonexistent 02:30 in Sydney produced %v", got)
	}
	first := time.Date(2026, 4, 4, 15, 30, 0, 0, time.UTC) // 02:30 AEDT on Apr 5
	got, ok = c.Last(at(syd, 2026, 4, 4, 12, 0), time.Date(2026, 4, 4, 16, 45, 0, 0, time.UTC).In(syd))
	if !ok || !got.Equal(first) {
		t.Fatalf("Sydney first 02:30: %v %v", got, ok)
	}
	if got, ok = c.Last(first, time.Date(2026, 4, 4, 16, 45, 0, 0, time.UTC).In(syd)); ok {
		t.Fatalf("repeated 02:30 in Sydney fired: %v", got)
	}
}

// wallMatches is an independent check of whether the instant u is a slot of
// the expression: wall fields match, and it is the first time those wall
// fields occur.
func wallMatches(c Cron, u time.Time) bool {
	w := u.In(u.Location())
	if w.Second() != 0 {
		return false
	}
	if c.minute&(1<<uint(w.Minute())) == 0 || c.hour&(1<<uint(w.Hour())) == 0 || !c.dayMatches(w.Year(), w.Month(), w.Day(), w.Weekday()) {
		return false
	}
	for _, back := range []time.Duration{30 * time.Minute, time.Hour, 2 * time.Hour} {
		e := w.Add(-back)
		if e.Year() == w.Year() && e.Month() == w.Month() && e.Day() == w.Day() && e.Hour() == w.Hour() && e.Minute() == w.Minute() {
			return false
		}
	}
	return true
}

func TestLastMatchesMinuteScanOverDSTWindows(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	exprs := []string{"* * * * *", "*/7 * * * *", "30 1 * * *", "0 2 * * *", "15,45 1-3 * * *", "0 * * * *", "30 2 * * 0", "0 0 8,1 3,11 *", "*/20 0-4 1-8 3,4,10,11 *"}
	windows := []struct {
		zone  string
		start time.Time
	}{
		{"America/New_York", time.Date(2026, 3, 6, 0, 0, 0, 0, time.UTC)},
		{"America/New_York", time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)},
		{"Australia/Sydney", time.Date(2026, 4, 3, 0, 0, 0, 0, time.UTC)},
		{"Australia/Sydney", time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)},
		{"Europe/London", time.Date(2026, 3, 28, 0, 0, 0, 0, time.UTC)},
		{"Europe/London", time.Date(2026, 10, 24, 0, 0, 0, 0, time.UTC)},
		{"UTC", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)},
	}
	for _, w := range windows {
		loc := mustLoc(t, w.zone)
		for _, expr := range exprs {
			c := mustCron(t, expr)
			for i := 0; i < 12; i++ {
				after := w.start.Add(time.Duration(rng.Intn(60*24*3)) * time.Minute)
				upTo := after.Add(time.Duration(1+rng.Intn(60*24*3)) * time.Minute).In(loc)
				var want time.Time
				found := false
				for u := upTo; u.After(after); u = u.Add(-time.Minute) {
					if wallMatches(c, u) {
						want, found = u, true
						break
					}
				}
				got, ok := c.Last(after, upTo)
				if ok != found || (ok && !got.Equal(want)) {
					t.Fatalf("%s %q Last(%v, %v) = %v,%v; scan found %v,%v", w.zone, expr, after.In(loc), upTo, got, ok, want, found)
				}
			}
		}
	}
}

func TestMatches(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	c := mustCron(t, "30 1 * * *")
	if !c.Matches(at(time.UTC, 2026, 11, 1, 5, 30).In(ny)) {
		t.Error("first 01:30 should match")
	}
	if c.Matches(at(time.UTC, 2026, 11, 1, 6, 30).In(ny)) {
		t.Error("repeated 01:30 should not match")
	}
	if c.Matches(at(ny, 2026, 11, 3, 1, 31)) || c.Matches(at(ny, 2026, 11, 3, 2, 30)) {
		t.Error("off-slot minute matched")
	}
	if !c.Matches(at(ny, 2026, 11, 3, 1, 30)) {
		t.Error("slot did not match")
	}
}
