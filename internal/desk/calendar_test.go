package desk

import (
	"math/rand"
	"strings"
	"testing"
	"time"
)

// officeHours is Monday to Friday 09:00-18:00, Saturday 09:00-13:00, Sunday
// closed, with New Year's Day 2027 a holiday.
func officeHours(z Zone) Calendar {
	c := Calendar{Zone: z, Holidays: []string{"2027-01-01"}}
	for d := time.Monday; d <= time.Friday; d++ {
		c.Week[d] = Window{Open: 9 * 60, Close: 18 * 60}
	}
	c.Week[time.Saturday] = Window{Open: 9 * 60, Close: 13 * 60}
	return c
}

func at(t *testing.T, z Zone, s string) time.Time {
	t.Helper()
	v, err := ParseLocal(s, z)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestWeekdaysOfTheWorkedDates(t *testing.T) {
	// The hand calculations below rely on these.
	if d := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC).Weekday(); d != time.Monday {
		t.Fatalf("28 Dec 2026 is a %s", d)
	}
	if d := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).Weekday(); d != time.Friday {
		t.Fatalf("1 Jan 2027 is a %s", d)
	}
}

func TestDeadlineByHand(t *testing.T) {
	cal := officeHours(India)
	cases := []struct {
		name, received string
		hours          int
		want           string
	}{
		{"inside hours, same day", "2026-12-28T10:00", 4, "2026-12-28T14:00"},
		{"runs over the close into the next morning", "2026-12-28T16:00", 4, "2026-12-29T11:00"},
		{"arrives after closing: clock starts at the next opening", "2026-12-28T20:00", 4, "2026-12-29T13:00"},
		{"arrives before opening", "2026-12-28T07:00", 4, "2026-12-28T13:00"},
		{"holiday skipped, short Saturday used", "2026-12-31T17:00", 4, "2027-01-02T12:00"},
		{"Saturday half day then Sunday closed", "2027-01-02T12:00", 4, "2027-01-04T12:00"},
		{"lands exactly on closing time and stays there", "2026-12-28T14:00", 4, "2026-12-28T18:00"},
		{"sixteen hours across two days", "2026-12-28T10:00", 16, "2026-12-29T17:00"},
		{"arrives on Sunday", "2027-01-03T10:00", 2, "2027-01-04T11:00"},
	}
	for _, c := range cases {
		got, err := cal.Deadline(at(t, India, c.received), time.Duration(c.hours)*time.Hour)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if want := at(t, India, c.want); !got.Equal(want) {
			t.Errorf("%s: due %s, want %s", c.name, Local(got, India), Local(want, India))
		}
	}
}

func TestDeadlineTwentyFourSeven(t *testing.T) {
	cal := Calendar{Zone: India, Always: true, Holidays: []string{"2026-12-29"}}
	got, err := cal.Deadline(at(t, India, "2026-12-28T22:00"), 4*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if want := at(t, India, "2026-12-29T02:00"); !got.Equal(want) {
		t.Fatalf("24x7 due %s, want %s (holidays do not stop a 24x7 clock)", Local(got, India), Local(want, India))
	}
}

func TestZonesReadWallClockInTheirOwnZone(t *testing.T) {
	cal := officeHours(Philippines)
	recv := at(t, Philippines, "2026-12-28T10:00")
	if recv.UTC().Hour() != 2 {
		t.Fatalf("10:00 PHT should be 02:00 UTC, got %s", recv.UTC())
	}
	got, _ := cal.Deadline(recv, 4*time.Hour)
	if got.UTC().Hour() != 6 {
		t.Fatalf("due should be 14:00 PHT = 06:00 UTC, got %s", got.UTC())
	}
	// The same instant read as Indian office hours is 07:30 IST, before opening.
	gotIN, _ := officeHours(India).Deadline(recv, 4*time.Hour)
	if want := at(t, India, "2026-12-28T13:00"); !gotIN.Equal(want) {
		t.Fatalf("IN due %s, want %s", Local(gotIN, India), Local(want, India))
	}
}

func TestCoveredByHand(t *testing.T) {
	cal := officeHours(India)
	cases := []struct {
		from, to string
		minutes  int
	}{
		{"2026-12-28T10:00", "2026-12-28T10:45", 45},
		{"2026-12-28T17:00", "2026-12-29T10:00", 120},
		{"2026-12-28T19:00", "2026-12-29T08:00", 0},
		{"2026-12-31T17:00", "2027-01-04T10:00", 60 + 240 + 60},
		{"2026-12-28T10:00", "2026-12-28T09:00", 0},
	}
	for _, c := range cases {
		got := cal.Covered(at(t, India, c.from), at(t, India, c.to))
		if got != time.Duration(c.minutes)*time.Minute {
			t.Errorf("covered %s..%s = %s, want %d min", c.from, c.to, got, c.minutes)
		}
	}
}

// Deadline and Covered are two separate walks; they must agree everywhere.
func TestDeadlineAndCoveredAgree(t *testing.T) {
	rng := rand.New(rand.NewSource(745))
	base := at(t, India, "2026-12-20T00:00")
	for _, cal := range []Calendar{officeHours(India), officeHours(Philippines), {Zone: India, Always: true}} {
		for i := 0; i < 2000; i++ {
			start := base.Add(time.Duration(rng.Intn(30*24*60)) * time.Minute)
			d := time.Duration(1+rng.Intn(60*40)) * time.Minute
			due, err := cal.Deadline(start, d)
			if err != nil {
				t.Fatal(err)
			}
			if got := cal.Covered(start, due); got != d {
				t.Fatalf("start %s, %s: covered up to the deadline is %s", start, d, got)
			}
			if got := cal.Covered(start, due.Add(-time.Minute)); got >= d {
				t.Fatalf("start %s, %s: deadline %s is not the first moment the time is used", start, d, due)
			}
		}
	}
}

func TestCalendarValidate(t *testing.T) {
	bad := []struct {
		cal  Calendar
		want string
	}{
		{Calendar{Zone: "SG", Always: true}, "is not IN"},
		{Calendar{Zone: India}, "covers no hours"},
		{Calendar{Zone: India, Week: [7]Window{1: {Open: 18 * 60, Close: 9 * 60}}}, "not a valid window"},
		{Calendar{Zone: India, Week: [7]Window{1: {Open: 0, Close: 1500}}}, "not a valid window"},
		{Calendar{Zone: India, Week: [7]Window{1: {Open: 540, Close: 1080}}, Holidays: []string{"1/1/2027"}}, "YYYY-MM-DD"},
		{Calendar{Zone: India, Week: [7]Window{1: {Open: 540, Close: 1080}}, Holidays: []string{"2027-01-01", "2027-01-01"}}, "twice"},
	}
	for _, b := range bad {
		if err := b.cal.Validate(); err == nil || !strings.Contains(err.Error(), b.want) {
			t.Errorf("%+v: got %v, want %q", b.cal, err, b.want)
		}
	}
	if err := officeHours(India).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestDeadlineGivesUpOnACalendarWithAlmostNoTime(t *testing.T) {
	cal := Calendar{Zone: India, Week: [7]Window{time.Monday: {Open: 540, Close: 541}}}
	if _, err := cal.Deadline(at(t, India, "2026-12-28T10:00"), 1000*time.Hour); err == nil {
		t.Fatal("a deadline 800 days out should be refused, not looped for ever")
	}
}

func TestParseDuration(t *testing.T) {
	good := map[string]int{"4": 240, "0:30": 30, "24:00": 1440, "1:05": 65, "": 0, " 8 ": 480}
	for in, want := range good {
		got, err := ParseDuration(in)
		if err != nil || got != want {
			t.Errorf("ParseDuration(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"1.5", "1,30", "4h", "-2", "1:5", "1:60", "+3", "abc", "9999"} {
		if _, err := ParseDuration(in); err == nil {
			t.Errorf("ParseDuration(%q) accepted", in)
		}
	}
}

func TestParseClockAndLocal(t *testing.T) {
	if m, err := ParseClock("24:00"); err != nil || m != 1440 {
		t.Fatal(m, err)
	}
	for _, in := range []string{"9", "24:01", "09:5", "x:00"} {
		if _, err := ParseClock(in); err == nil {
			t.Errorf("ParseClock(%q) accepted", in)
		}
	}
	if _, err := ParseLocal("29/12/2026 10:00", India); err == nil {
		t.Error("a non-ISO date was accepted")
	}
}
