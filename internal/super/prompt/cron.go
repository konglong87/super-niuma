package prompt

import (
	"strconv"
	"strings"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
)

// MaxScheduleBytes bounds a stored cron expression.
const MaxScheduleBytes = 128

// Cron is a parsed five-field expression: minute hour day-of-month month
// day-of-week. Each field accepts "*", numbers, ranges ("a-b"), lists ("a,b")
// and steps ("*/n", "a-b/n", "a/n"). Day-of-week takes 0-7 with both 0 and 7
// meaning Sunday. When both day-of-month and day-of-week are restricted a day
// matches if either one does; when either starts with "*" both must match.
//
// Slots are wall-clock times in the location of the time handed to Last. A
// wall-clock time that does not exist there (the hour skipped when clocks go
// forward) is not a slot. A time that happens twice (clocks go back) is a slot
// once, at its first occurrence.
type Cron struct {
	expr    string
	minute  uint64
	hour    uint32
	dom     uint32
	month   uint16
	dow     uint8
	domStar bool
	dowStar bool
}

// String returns the normalized expression: fields separated by single spaces.
func (c Cron) String() string { return c.expr }

// ParseCron parses a five-field expression. Malformed input is control.ErrInvalid.
func ParseCron(expr string) (Cron, error) {
	if len(expr) > MaxScheduleBytes {
		return Cron{}, control.ErrInvalid
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return Cron{}, control.ErrInvalid
	}
	c := Cron{expr: strings.Join(fields, " "), domStar: fields[2][0] == '*', dowStar: fields[4][0] == '*'}
	var ok [5]bool
	c.minute, ok[0] = parseField(fields[0], 0, 59)
	var h, d uint64
	h, ok[1] = parseField(fields[1], 0, 23)
	d, ok[2] = parseField(fields[2], 1, 31)
	var m, w uint64
	m, ok[3] = parseField(fields[3], 1, 12)
	w, ok[4] = parseField(fields[4], 0, 7)
	for _, good := range ok {
		if !good {
			return Cron{}, control.ErrInvalid
		}
	}
	c.hour, c.dom, c.month = uint32(h), uint32(d), uint16(m)
	// 7 is Sunday too.
	c.dow = uint8(w&0x7f) | uint8(w>>7&1)
	return c, nil
}

// parseField returns the bit set of one field, bit n set when value n matches.
func parseField(s string, lo, hi int) (uint64, bool) {
	var set uint64
	for _, item := range strings.Split(s, ",") {
		rangePart, stepPart, hasStep := strings.Cut(item, "/")
		step := 1
		if hasStep {
			n, ok := parseNumber(stepPart)
			if !ok || n < 1 {
				return 0, false
			}
			step = n
		}
		from, to := lo, hi
		switch {
		case rangePart == "*":
		case strings.Contains(rangePart, "-"):
			a, b, _ := strings.Cut(rangePart, "-")
			x, okA := parseNumber(a)
			y, okB := parseNumber(b)
			if !okA || !okB || x > y {
				return 0, false
			}
			from, to = x, y
		default:
			n, ok := parseNumber(rangePart)
			if !ok {
				return 0, false
			}
			from = n
			if !hasStep {
				to = n
			}
		}
		if from < lo || to > hi {
			return 0, false
		}
		for v := from; v <= to; v += step {
			set |= 1 << uint(v)
		}
	}
	return set, set != 0
}

// parseNumber accepts plain decimal digits only (no sign, no space).
func parseNumber(s string) (int, bool) {
	if s == "" || len(s) > 3 {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

func (c Cron) dayMatches(y int, m time.Month, d int, wd time.Weekday) bool {
	if c.month&(1<<uint(m)) == 0 {
		return false
	}
	inMonth, inWeek := c.dom&(1<<uint(d)) != 0, c.dow&(1<<uint(wd)) != 0
	if c.domStar || c.dowStar {
		return inMonth && inWeek
	}
	return inMonth || inWeek
}

// resolve maps a wall-clock time in loc to its first instant. ok is false when
// that wall-clock time does not exist in loc.
func resolve(y int, mo time.Month, d, h, mi int, loc *time.Location) (time.Time, bool) {
	guess := time.Date(y, mo, d, h, mi, 0, 0, loc)
	asUTC := time.Date(y, mo, d, h, mi, 0, 0, time.UTC)
	var best time.Time
	found := false
	// Every offset in effect within a day of the guess is a candidate.
	for _, probe := range []time.Time{guess.Add(-24 * time.Hour), guess, guess.Add(24 * time.Hour)} {
		_, off := probe.Zone()
		u := asUTC.Add(-time.Duration(off) * time.Second)
		w := u.In(loc)
		if w.Year() != y || w.Month() != mo || w.Day() != d || w.Hour() != h || w.Minute() != mi {
			continue
		}
		if !found || u.Before(best) {
			best, found = u, true
		}
	}
	return best, found
}

// Last returns the latest slot in the half-open interval (after, upTo], in
// upTo's location, and false when there is none.
func (c Cron) Last(after, upTo time.Time) (time.Time, bool) {
	if !upTo.After(after) {
		return time.Time{}, false
	}
	loc := upTo.Location()
	local := upTo.In(loc)
	floor := after.In(loc)
	y, mo, d := local.Date()
	fy, fmo, fd := floor.Date()
	// Walk days backwards from upTo's date down to after's date.
	for {
		day := time.Date(y, mo, d, 12, 0, 0, 0, loc)
		if c.dayMatches(day.Year(), day.Month(), day.Day(), day.Weekday()) {
			for h := 23; h >= 0; h-- {
				if c.hour&(1<<uint(h)) == 0 {
					continue
				}
				for mi := 59; mi >= 0; mi-- {
					if c.minute&(1<<uint(mi)) == 0 {
						continue
					}
					u, ok := resolve(day.Year(), day.Month(), day.Day(), h, mi, loc)
					if !ok || u.After(upTo) {
						continue
					}
					if !u.After(after) {
						// Slots only get older from here within this day.
						break
					}
					return u.In(loc), true
				}
			}
		}
		if y == fy && mo == fmo && d == fd {
			return time.Time{}, false
		}
		y, mo, d = day.AddDate(0, 0, -1).Date()
	}
}

// Matches reports whether t is exactly a slot.
func (c Cron) Matches(t time.Time) bool {
	slot, ok := c.Last(t.Add(-time.Minute), t)
	return ok && slot.Equal(t)
}
