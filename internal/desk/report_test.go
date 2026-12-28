package desk

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Mislead 4: the report must not read better than the tickets were.
func TestReportCountsOpenBreachesAndLeavesOutWhatIsNotJudged(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T17:00")
	met := f.open("2026-12-28T10:00", 1, "Powai")
	must(f.d.Respond(met.ID, at(t, India, "2026-12-28T11:00"), "", f.now))
	must(f.d.Resolve(met.ID, at(t, India, "2026-12-28T15:00"), "fixed", f.now))
	must(f.d.RecordScore(met.ID, Score{Score: 5, Source: "call"}, f.now))

	late := f.open("2026-12-28T10:00", 1, "Powai")
	must(f.d.Respond(late.ID, at(t, India, "2026-12-28T12:30"), "", f.now))
	must(f.d.Resolve(late.ID, at(t, India, "2026-12-28T16:00"), "fixed", f.now))
	must(f.d.RecordScore(late.ID, Score{Score: 4, Source: "call"}, f.now))

	openPastDue := f.open("2026-12-28T13:00", 1, "Powai") // response due 15:00, nothing recorded, now 17:00
	pending := f.open("2026-12-28T16:30", 2, "Powai")     // due 20:30 tomorrow-ish: not yet judged
	noSLA := f.open("2026-12-28T16:00", 4, "Powai")
	void := f.open("2026-12-28T16:00", 1, "Powai")
	must(f.d.VoidTicket(void.ID, "duplicate", f.now))
	_ = openPastDue
	_ = pending
	_ = noSLA

	r := must(f.d.BuildReport("", "2026-12-28", "2026-12-28", f.now))
	c := r.Clients[0]
	if c.Tickets != 5 || c.Voided != 1 {
		t.Fatalf("tickets %d voided %d", c.Tickets, c.Voided)
	}
	resp := c.Response
	if resp.Met != 1 || resp.Breached != 2 || resp.OpenBreached != 1 || resp.Pending != 1 || resp.NoSLA != 1 {
		t.Fatalf("response tally %+v", resp)
	}
	if resp.Percent != "33.3" {
		t.Fatalf("1 met of 3 judged = 33.3%% (rounded down), got %s", resp.Percent)
	}
	// Resolution: met (15:00 <= 18:00), late resolved 16:00 <= 18:00 met, open past due? due 13:00+8h = Tue 12:00: pending.
	if c.Resolution.Met != 2 || c.Resolution.Breached != 0 || c.Resolution.Pending != 2 || c.Resolution.Percent != "100.0" {
		t.Fatalf("resolution tally %+v", c.Resolution)
	}
	if c.Scored != 2 || c.ScoreAvg != "4.50" || c.Unscored != 0 {
		t.Fatalf("csat %d %s %d", c.Scored, c.ScoreAvg, c.Unscored)
	}
	if c.ByPriority[0][0].Breached != 2 || c.ByPriority[3][0].NoSLA != 1 {
		t.Fatalf("by priority %+v", c.ByPriority)
	}
	if r.HeadSeq != len(f.d.Entries) || len(r.Head) != 64 {
		t.Fatal("report must carry the head of the chain")
	}
	var buf bytes.Buffer
	if err := r.WriteCSV(&buf); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "919820012345") || strings.Count(buf.String(), "\n") != 7 {
		t.Fatalf("CSV: phone leaked or wrong rows:\n%s", buf.String())
	}
	// Review: lateness is wall-clock minutes, not covered minutes; a column
	// read as covered time overstates a weekend breach many times over.
	if !strings.Contains(buf.String(), "late_by_wall_clock_min_response,late_by_wall_clock_min_resolution") {
		t.Fatalf("CSV must say the lateness is wall clock:\n%s", strings.SplitN(buf.String(), "\n", 2)[0])
	}
}

func TestPercentRoundsDownNeverUp(t *testing.T) {
	cases := map[[2]int]string{{999, 1000}: "99.9", {2499, 2500}: "99.9", {1, 3}: "33.3", {2, 3}: "66.6", {0, 4}: "0.0", {4, 4}: "100.0", {0, 0}: ""}
	for in, want := range cases {
		if got := Percent(in[0], in[1]); got != want {
			t.Errorf("Percent(%d, %d) = %q, want %q", in[0], in[1], got, want)
		}
	}
}

func TestReportPeriodUsesTheContractZoneDay(t *testing.T) {
	f := newFixture(t)
	// 00:30 IST on 29 Dec is still 28 Dec in UTC; it belongs to the 29th.
	f.clock("2026-12-29T09:00")
	f.open("2026-12-29T00:30", 1, "Powai")
	if r := must(f.d.BuildReport("C-001", "2026-12-28", "2026-12-28", f.now)); r.Clients[0].Tickets != 0 {
		t.Fatal("counted on the UTC day")
	}
	if r := must(f.d.BuildReport("C-001", "2026-12-29", "2026-12-29", f.now)); r.Clients[0].Tickets != 1 {
		t.Fatal("missing on the local day")
	}
	if _, err := f.d.BuildReport("", "2026-12-29", "2026-12-28", f.now); err == nil {
		t.Fatal("backwards period")
	}
	if _, err := f.d.BuildReport("C-404", "2026-12-29", "2026-12-29", f.now); err == nil {
		t.Fatal("unknown contract")
	}
}

// Trap 16: a correction recorded late gives the same report as one recorded
// before the rest of the ticket's history.
func TestCorrectionOrderDoesNotChangeTheReport(t *testing.T) {
	build := func(correctFirst bool) Report {
		f := newFixture(t)
		f.clock("2026-12-28T17:00")
		tk := f.open("2026-12-28T10:00", 1, "Powai")
		must(f.d.Respond(tk.ID, at(t, India, "2026-12-28T12:30"), "", f.now))
		correct := func() {
			must(f.d.Correct(tk.ID, "responded", at(t, India, "2026-12-28T11:50"), 0, "call log", f.now))
		}
		if correctFirst {
			correct()
		}
		must(f.d.Resolve(tk.ID, at(t, India, "2026-12-28T16:00"), "fixed", f.now))
		must(f.d.RecordScore(tk.ID, Score{Score: 3, Source: "call"}, f.now))
		if !correctFirst {
			correct()
		}
		return must(f.d.BuildReport("", "2026-12-28", "2026-12-28", f.now))
	}
	a, b := build(true).Clients[0], build(false).Clients[0]
	if a.Response != b.Response || a.Resolution != b.Resolution || a.ScoreAvg != b.ScoreAvg || a.Corrected != 1 || b.Corrected != 1 {
		t.Fatalf("in order %+v / late %+v", a.Response, b.Response)
	}
	if a.Response.Met != 1 {
		t.Fatalf("corrected response 11:50 is met: %+v", a.Response)
	}
}

// Mislead 6: an entry changed in the file after it was written is found, and
// its position named.
func TestTamperedFileIsFoundAndNamed(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T13:00")
	tk := f.open("2026-12-28T10:00", 1, "Powai")
	must(f.d.Respond(tk.ID, at(t, India, "2026-12-28T12:30"), "", f.now))
	must(f.d.Resolve(tk.ID, f.now, "fixed", f.now))
	raw, _ := json.MarshalIndent(f.d.Entries, "", "  ")

	// Someone moves the response from 12:30 to 11:30 IST in the file.
	forged := strings.Replace(string(raw), "2026-12-28T07:00:00Z", "2026-12-28T06:00:00Z", 1)
	if forged == string(raw) {
		t.Fatal("the forged time was not found to change")
	}
	var back []Entry
	if err := json.Unmarshal([]byte(forged), &back); err != nil {
		t.Fatal(err)
	}
	d2, err := Replay(back)
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	for i, e := range f.d.Entries {
		if e.Kind == KindRespond {
			want = i
		}
	}
	if d2.Broken == nil || d2.Broken.Index != want {
		t.Fatalf("break %+v, want at index %d", d2.Broken, want)
	}
	if _, err := d2.Respond(tk.ID, f.now, "", f.now); err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Fatalf("a broken log must refuse new entries: %v", err)
	}
	// Recomputing the forged entry's own hash still breaks the link to the next.
	back[want].Hash, _ = ComputeHash(back[want])
	if b := Verify(back); b == nil || b.Index != want+1 {
		t.Fatalf("re-hashing one entry must break the next link: %+v", b)
	}
	// Deleting an entry is found too.
	cut := append(append([]Entry{}, back[:2]...), back[3:]...)
	if b := Verify(cut); b == nil || b.Index != 2 {
		t.Fatalf("a deleted entry: %+v", b)
	}
	// An unknown version tag is named, not trusted.
	back[0].V = "sla-desk-entry-v9"
	if b := Verify(back); b == nil || b.Index != 0 || !strings.Contains(b.Reason, "version") {
		t.Fatalf("%+v", b)
	}
}

func TestReplayRefusesANonsenseLog(t *testing.T) {
	f := newFixture(t)
	tk := f.open("2026-12-28T09:00", 1, "Powai")
	_ = tk
	entries := append([]Entry{}, f.d.Entries...)
	entries[len(entries)-2].Open = nil // the open entry, now empty
	if _, err := Replay(entries); err == nil {
		t.Fatal("a log that cannot be replayed opened")
	}
	_ = time.Now
}
