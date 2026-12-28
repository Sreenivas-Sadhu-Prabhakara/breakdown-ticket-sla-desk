// Package desk is the pure logic of the breakdown ticket and SLA desk: the
// business-time clock, the append-only hash-chained event log, the replay
// that derives every ticket from that log, the auto-assignment rule and the
// per-client adherence report. It does no input or output of its own.
package desk

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Zone is the clock a contract's hours are read in. Both zones are fixed
// offsets: India (Asia/Kolkata) and the Philippines (Asia/Manila) observe no
// daylight saving, so a fixed offset is exact for every date this tool handles.
type Zone string

const (
	India       Zone = "IN"
	Philippines Zone = "PH"
)

var (
	ist = time.FixedZone("IST", 5*3600+30*60)
	pht = time.FixedZone("PHT", 8*3600)
)

// Location returns the time zone for the contract clock, or an error for a
// zone this tool does not know.
func (z Zone) Location() (*time.Location, error) {
	switch z {
	case India:
		return ist, nil
	case Philippines:
		return pht, nil
	}
	return nil, fmt.Errorf("zone %q is not IN (India, UTC+05:30) or PH (Philippines, UTC+08:00)", string(z))
}

// Label is how the zone is named beside every time the interface shows.
func (z Zone) Label() string {
	switch z {
	case India:
		return "IST, UTC+05:30"
	case Philippines:
		return "PHT, UTC+08:00"
	}
	return string(z)
}

// Window is one day's covered hours, in minutes after local midnight.
// Open == Close == 0 means the day is not covered at all.
type Window struct {
	Open  int `json:"open"`
	Close int `json:"close"`
}

func (w Window) closed() bool { return w.Open == 0 && w.Close == 0 }

// Calendar is when a contract's clock runs. A 24x7 contract counts every
// minute. Any other contract counts only the covered hours of each weekday,
// and none of a listed holiday.
type Calendar struct {
	Zone     Zone      `json:"zone"`
	Always   bool      `json:"always"`             // 24x7: every minute counts, holidays ignored
	Week     [7]Window `json:"week"`               // indexed by time.Weekday, Sunday = 0
	Holidays []string  `json:"holidays,omitempty"` // YYYY-MM-DD in the contract's zone
}

// maxCalendarDays bounds every walk across the calendar, so a calendar with
// almost no covered time cannot hang the tool.
const maxCalendarDays = 800

// Validate refuses a calendar the clock cannot run on.
func (c Calendar) Validate() error {
	if _, err := c.Zone.Location(); err != nil {
		return err
	}
	if c.Always {
		return nil
	}
	covered := false
	for day, w := range c.Week {
		if w.closed() {
			continue
		}
		if w.Open < 0 || w.Close > 1440 || w.Open >= w.Close {
			return fmt.Errorf("%s: covered hours %s to %s are not a valid window (opening must come before closing, within the day)",
				time.Weekday(day), HHMM(w.Open), HHMM(w.Close))
		}
		covered = true
	}
	if !covered {
		return errors.New("the contract covers no hours on any day: tick 24x7 or give at least one day its hours")
	}
	seen := map[string]bool{}
	for _, h := range c.Holidays {
		if _, err := time.Parse("2006-01-02", h); err != nil {
			return fmt.Errorf("holiday %q is not a date in the form YYYY-MM-DD", h)
		}
		if seen[h] {
			return fmt.Errorf("holiday %s is listed twice", h)
		}
		seen[h] = true
	}
	return nil
}

func (c Calendar) holiday(day time.Time) bool {
	key := day.Format("2006-01-02")
	for _, h := range c.Holidays {
		if h == key {
			return true
		}
	}
	return false
}

// window returns the covered span of the local day that starts at midnight,
// and whether the day is covered at all.
func (c Calendar) window(midnight time.Time) (time.Time, time.Time, bool) {
	w := c.Week[midnight.Weekday()]
	if w.closed() || c.holiday(midnight) {
		return time.Time{}, time.Time{}, false
	}
	return midnight.Add(time.Duration(w.Open) * time.Minute), midnight.Add(time.Duration(w.Close) * time.Minute), true
}

func localMidnight(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// Deadline is the moment at which d of covered time has run since start. A
// complaint that arrives outside covered hours starts its clock at the next
// opening. A deadline that falls exactly on a closing time stays on it.
func (c Calendar) Deadline(start time.Time, d time.Duration) (time.Time, error) {
	if d <= 0 {
		return time.Time{}, errors.New("an SLA must be longer than zero")
	}
	loc, err := c.Zone.Location()
	if err != nil {
		return time.Time{}, err
	}
	if c.Always {
		return start.Add(d), nil
	}
	t := start.In(loc)
	remaining := d
	midnight := localMidnight(t)
	for i := 0; i < maxCalendarDays; i++ {
		if open, close, ok := c.window(midnight); ok {
			if t.Before(open) {
				t = open
			}
			if t.Before(close) {
				avail := close.Sub(t)
				if remaining <= avail {
					return t.Add(remaining), nil
				}
				remaining -= avail
			}
		}
		midnight = midnight.AddDate(0, 0, 1)
		t = midnight
	}
	return time.Time{}, fmt.Errorf("the contract calendar has too little covered time to reach the deadline within %d days", maxCalendarDays)
}

// Covered is how much covered time lies between start and end. It is zero
// when end is not after start.
func (c Calendar) Covered(start, end time.Time) time.Duration {
	if !end.After(start) {
		return 0
	}
	if c.Always {
		return end.Sub(start)
	}
	loc, err := c.Zone.Location()
	if err != nil {
		return 0
	}
	s, e := start.In(loc), end.In(loc)
	var total time.Duration
	for midnight := localMidnight(s); midnight.Before(e); midnight = midnight.AddDate(0, 0, 1) {
		open, close, ok := c.window(midnight)
		if !ok {
			continue
		}
		if open.Before(s) {
			open = s
		}
		if close.After(e) {
			close = e
		}
		if close.After(open) {
			total += close.Sub(open)
		}
	}
	return total
}

// HHMM writes minutes as hours and minutes, the way contracts state them.
func HHMM(minutes int) string {
	return fmt.Sprintf("%d:%02d", minutes/60, minutes%60)
}

// ParseDuration reads an SLA as the contract states it: whole hours ("4"),
// or hours and minutes ("0:30", "24:00"). Blank means no commitment and gives
// zero. Decimals are refused, because "1.5" is read by some as 1 h 30 min and
// by others as 1 h 50 min.
func ParseDuration(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, nil
	}
	if strings.ContainsAny(s, ".,") {
		return 0, fmt.Errorf("%q: write hours and minutes as H:MM (1 h 30 min is 1:30), not with a decimal point or comma", raw)
	}
	hours, minutes := s, "0"
	if i := strings.IndexByte(s, ':'); i >= 0 {
		hours, minutes = s[:i], s[i+1:]
		if len(minutes) != 2 {
			return 0, fmt.Errorf("%q: minutes after the colon need two digits, as in 4:05", raw)
		}
	}
	h, err := strconv.Atoi(hours)
	if err != nil || h < 0 || strings.HasPrefix(hours, "+") {
		return 0, fmt.Errorf("%q is not a time in hours (4) or hours and minutes (4:30)", raw)
	}
	m, err := strconv.Atoi(minutes)
	if err != nil || m < 0 || m > 59 {
		return 0, fmt.Errorf("%q: minutes must be 00 to 59", raw)
	}
	total := h*60 + m
	if total > 60*24*90 {
		return 0, fmt.Errorf("%q is longer than 90 days; check the contract", raw)
	}
	return total, nil
}

// ParseClock reads a time of day "HH:MM" as minutes after midnight; "24:00"
// is allowed as a closing time.
func ParseClock(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	parts := strings.Split(s, ":")
	if len(parts) != 2 || len(parts[1]) != 2 {
		return 0, fmt.Errorf("%q is not a time of day like 09:00", raw)
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || m < 0 || m > 59 || h*60+m > 1440 {
		return 0, fmt.Errorf("%q is not a time of day between 00:00 and 24:00", raw)
	}
	return h*60 + m, nil
}

// ParseLocal reads a datetime-local value ("2026-12-29T14:05") in the
// contract's zone.
func ParseLocal(raw string, z Zone) (time.Time, error) {
	loc, err := z.Location()
	if err != nil {
		return time.Time{}, err
	}
	s := strings.TrimSpace(raw)
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a date and time (YYYY-MM-DDTHH:MM)", raw)
}
