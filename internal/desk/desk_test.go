package desk

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A made-up contract: office hours, P1 2 h response / 8 h resolution, P2
// 4 h / 16 h, P3 8 h / no resolution commitment, P4 nothing at all.
func sampleContract() Contract {
	return Contract{
		Client:    "Sample Towers Pvt Ltd",
		Calendar:  officeHours(India),
		Terms:     [4]Terms{{120, 480}, {240, 960}, {480, 0}, {0, 0}},
		AtRiskPct: 75,
		Level1:    Contact{Name: "Supervisor", Phone: "91 90000 00001"},
		Level2:    Contact{Name: "Manager", Phone: "+91 90000 00002"},
	}
}

type fixture struct {
	t   *testing.T
	d   *Desk
	now time.Time
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{t: t, d: New(), now: at(t, India, "2026-12-28T09:00")}
	if _, _, err := f.d.PutContract(sampleContract(), f.now); err != nil {
		t.Fatal(err)
	}
	for _, g := range []Engineer{
		{Name: "Ravi", Phone: "919000000011", Zones: []string{"Andheri East", "Powai"}, Active: true},
		{Name: "Meera", Phone: "919000000012", Zones: []string{"andheri-east"}, Active: true},
		{Name: "Old Hand", Zones: []string{"Andheri East"}, Active: false},
	} {
		if _, err := f.d.PutEngineer(g, f.now); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *fixture) clock(s string) time.Time { f.t.Helper(); f.now = at(f.t, India, s); return f.now }

func (f *fixture) open(received string, priority int, zone string) *Ticket {
	f.t.Helper()
	tk, _, err := f.d.OpenTicket(OpenRequest{Contract: "C-001", Priority: priority, Channel: "whatsapp",
		Received: at(f.t, India, received), Site: "Tower B lift lobby", Zone: zone, Problem: "Lift stuck at 3rd floor",
		Reporter: "Facility desk", Phone: "91 98200 12345", Auto: true}, f.now)
	if err != nil {
		f.t.Fatal(err)
	}
	return tk
}

// must panics on an error, which fails the test with the line that caused it.
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// Mislead 1: the clock must start when the complaint arrived, not when it was typed in.
func TestClockStartsAtArrivalNotAtRecording(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T13:00")
	tk := f.open("2026-12-28T10:00", 1, "Andheri East") // a WhatsApp from 10:00, typed in at 13:00
	v := f.d.View(tk, f.now)
	if want := at(t, India, "2026-12-28T12:00"); !v.Response.Deadline.Equal(want) {
		t.Fatalf("response due %s, want 12:00 (2 h from arrival)", Local(*v.Response.Deadline, India))
	}
	if v.Response.State != StateBreached || v.Response.LateBy != 60 {
		t.Fatalf("logged three hours late, the response is already breached by 60 min; got %s %d", v.Response.State, v.Response.LateBy)
	}
	if !v.LateLogged || v.LogDelayMin != 180 {
		t.Fatalf("the late logging must show: %v %d", v.LateLogged, v.LogDelayMin)
	}
	if !tk.Recorded.Equal(f.now) {
		t.Fatal("the recording time is the tool's clock")
	}
	// A complaint cannot arrive in the future.
	if _, _, err := f.d.OpenTicket(OpenRequest{Contract: "C-001", Priority: 1, Channel: "call", Received: f.now.Add(10 * time.Minute),
		Site: "x", Problem: "y"}, f.now); err == nil {
		t.Fatal("a future arrival time was accepted")
	}
	if _, _, err := f.d.OpenTicket(OpenRequest{Contract: "C-001", Priority: 1, Channel: "call", Site: "x", Problem: "y"}, f.now); err == nil {
		t.Fatal("a ticket without an arrival time was accepted")
	}
}

// Mislead 5: assigning is not responding; times out of order are refused.
func TestAssignmentIsNotAResponseAndOrderIsEnforced(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T10:05")
	tk := f.open("2026-12-28T10:00", 1, "Andheri East")
	if tk.Current() == nil {
		t.Fatal("auto-assign should have picked someone")
	}
	f.clock("2026-12-28T12:30")
	v := f.d.View(tk, f.now)
	if v.Response.State != StateBreached {
		t.Fatalf("assigned but never responded: response must be breached at 12:30, got %s", v.Response.State)
	}
	if _, err := f.d.Resolve(tk.ID, f.now, "fixed", f.now); err == nil {
		t.Fatal("resolved without a response")
	}
	if _, err := f.d.Respond(tk.ID, at(t, India, "2026-12-28T09:59"), "", f.now); err == nil {
		t.Fatal("response before arrival accepted")
	}
	if _, err := f.d.Respond(tk.ID, f.now.Add(time.Hour), "", f.now); err == nil {
		t.Fatal("future response accepted")
	}
	must(f.d.Respond(tk.ID, at(t, India, "2026-12-28T11:30"), "Engineer on site", f.now))
	if _, err := f.d.Respond(tk.ID, at(t, India, "2026-12-28T11:40"), "", f.now); err == nil {
		t.Fatal("a second response replaced the first")
	}
	if _, err := f.d.Resolve(tk.ID, at(t, India, "2026-12-28T11:00"), "fixed", f.now); err == nil {
		t.Fatal("fix before response accepted")
	}
	if _, err := f.d.Resolve(tk.ID, f.now, "  ", f.now); err == nil {
		t.Fatal("fix without saying what was done accepted")
	}
	must(f.d.Resolve(tk.ID, f.now, "Reset the overload relay", f.now))
	v = f.d.View(tk, f.now)
	if v.Response.State != StateMet || v.Resolution.State != StateMet {
		t.Fatalf("response 11:30 <= 12:00 and fix 12:30 <= 18:00 are both met: %s %s", v.Response.State, v.Resolution.State)
	}
}

func TestBoundaryExactlyAtDueIsMetOneMinuteLaterIsNot(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T15:00")
	a := f.open("2026-12-28T10:00", 1, "Powai")
	b := f.open("2026-12-28T10:00", 1, "Powai")
	must(f.d.Respond(a.ID, at(t, India, "2026-12-28T12:00"), "", f.now))
	must(f.d.Respond(b.ID, at(t, India, "2026-12-28T12:01"), "", f.now))
	if s := f.d.View(a, f.now).Response.State; s != StateMet {
		t.Fatalf("at due: %s", s)
	}
	if s := f.d.View(b, f.now).Response; s.State != StateBreached || s.LateBy != 1 {
		t.Fatalf("one minute late: %+v", s)
	}
}

// The rule printed in the interface: a due time that falls on closing time
// is not pushed to the next morning, so a response after closing is late.
func TestDueAtClosingTimeThenRespondedAfterClosingIsLate(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T19:00")
	tk := f.open("2026-12-28T16:00", 1, "Powai") // 2 h from 16:00 = 18:00, closing time
	must(f.d.Respond(tk.ID, at(t, India, "2026-12-28T18:30"), "", f.now))
	k := f.d.View(tk, f.now).Response
	if k.State != StateBreached || k.LateBy != 30 || k.UsedMin != 120 {
		t.Fatalf("%+v", k)
	}
}

func TestAtRiskAndEscalationLevels(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T10:00")
	tk := f.open("2026-12-28T10:00", 1, "Powai")
	f.clock("2026-12-28T11:29") // 89 of 120 min used: under 75%? 90 is the line
	if v := f.d.View(tk, f.now); v.Response.State != StateRunning || v.Escalation != 0 || v.Response.LeftMin != 31 {
		t.Fatalf("at 89 min: %+v esc %d", v.Response, v.Escalation)
	}
	f.clock("2026-12-28T11:30")
	v := f.d.View(tk, f.now)
	if v.Response.State != StateAtRisk || v.Escalation != 1 {
		t.Fatalf("at 90 min (75%%): %s esc %d", v.Response.State, v.Escalation)
	}
	if _, err := f.d.PrepareNotice(tk.ID, "escalate-2", f.now); err == nil {
		t.Fatal("a level 2 escalation was prepared before the breach")
	}
	n := must(f.d.PrepareNotice(tk.ID, "escalate-1", f.now))
	if n.Phone != "919000000001" || n.Sent != nil || !strings.Contains(n.Text, "at risk") {
		t.Fatalf("%+v", n)
	}
	if got := f.d.View(tk, f.now).Escalations[1]; got != "prepared, not marked sent" {
		t.Fatalf("a prepared message must not read as sent: %q", got)
	}
	must(f.d.MarkSent(n.ID, f.now))
	if _, err := f.d.MarkSent(n.ID, f.now); err == nil {
		t.Fatal("marked sent twice")
	}
	if got := f.d.View(tk, f.now).Escalations[1]; got != "marked sent" {
		t.Fatal(got)
	}
	f.clock("2026-12-28T12:10")
	v = f.d.View(tk, f.now)
	if v.Escalation != 2 || v.Escalations[2] != "not prepared" {
		t.Fatalf("breached: esc %d %q", v.Escalation, v.Escalations[2])
	}
	n2 := must(f.d.PrepareNotice(tk.ID, "escalate-2", f.now))
	if !strings.Contains(n2.Text, "BREACHED") || !strings.Contains(n2.Text, "late by 0:10") {
		t.Fatal(n2.Text)
	}
}

func TestNoCommitmentIsNotMet(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T10:00")
	tk := f.open("2026-12-28T10:00", 4, "Powai")
	v := f.d.View(tk, f.now)
	if v.Response.State != StateNone || v.Resolution.State != StateNone || v.Response.Deadline != nil {
		t.Fatalf("%+v", v.Response)
	}
}

// Mislead 3: a contract changed later must not change what an earlier ticket was promised.
func TestContractChangeKeepsTheSnapshotAndNamesOpenTickets(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T10:00")
	tk := f.open("2026-12-28T10:00", 1, "Powai")
	c := sampleContract()
	c.ID = "C-001"
	c.Terms[0].Response = 480 // relax P1 to 8 h
	_, older, err := f.d.PutContract(c, f.now)
	if err != nil {
		t.Fatal(err)
	}
	if len(older) != 1 || !strings.Contains(older[0], tk.ID) {
		t.Fatalf("the open ticket on version 1 must be named: %v", older)
	}
	f.clock("2026-12-28T13:00")
	v := f.d.View(tk, f.now)
	if v.Version != 1 || v.Response.Committed != 120 || v.Response.State != StateBreached {
		t.Fatalf("ticket must keep version 1's 2 h: %+v", v.Response)
	}
	later := f.open("2026-12-28T13:00", 1, "Powai")
	if f.d.View(later, f.now).Response.Committed != 480 || later.Open.Contract.Version != 2 {
		t.Fatal("a new ticket takes the new version")
	}
	if len(f.d.ContractVersions("C-001")) != 2 {
		t.Fatal("both versions are kept")
	}
}

func TestContractValidation(t *testing.T) {
	f := newFixture(t)
	dup := sampleContract()
	dup.Client = "SAMPLE TOWERS PVT. LTD."
	if _, _, err := f.d.PutContract(dup, f.now); err == nil || !strings.Contains(err.Error(), "looks the same") {
		t.Fatalf("a look-alike client was added as a second contract: %v", err)
	}
	bad := sampleContract()
	bad.Client = "Other"
	bad.Terms = [4]Terms{}
	if _, _, err := f.d.PutContract(bad, f.now); err == nil {
		t.Fatal("a contract with no commitments")
	}
	bad.Terms[0] = Terms{Response: 240, Resolution: 120}
	if _, _, err := f.d.PutContract(bad, f.now); err == nil {
		t.Fatal("resolution shorter than response")
	}
	bad.Terms[0] = Terms{Response: 60, Resolution: 120}
	bad.AtRiskPct = 100
	if _, _, err := f.d.PutContract(bad, f.now); err == nil {
		t.Fatal("at-risk 100%")
	}
	bad.AtRiskPct = 80
	bad.Level1.Phone = "09171234567"
	if _, _, err := f.d.PutContract(bad, f.now); err == nil || !strings.Contains(err.Error(), "country code") {
		t.Fatalf("a phone without country code: %v", err)
	}
}

// Auto-assign: zones typed two ways are one zone; fewest open tickets wins;
// nobody covering the zone leaves the ticket open but unassigned, loudly.
func TestAutoAssign(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T10:00")
	a := f.open("2026-12-28T10:00", 2, "ANDHERI  east")
	if cur := a.Current(); cur == nil || cur.Name != "Ravi" || !cur.Auto || !strings.Contains(cur.Reason, "fewest of 2") {
		t.Fatalf("first: %+v (inactive Old Hand must not count)", cur)
	}
	b := f.open("2026-12-28T10:00", 2, "Andheri-East")
	if cur := b.Current(); cur == nil || cur.Name != "Meera" {
		t.Fatalf("second goes to the one with fewer open: %+v", cur)
	}
	tk, warning, err := f.d.OpenTicket(OpenRequest{Contract: "C-001", Priority: 1, Channel: "missed-call",
		Received: f.now, Site: "Site", Zone: "Thane", Problem: "DG set will not start", Auto: true}, f.now)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Current() != nil || !strings.Contains(warning, "no active engineer covers zone") {
		t.Fatalf("unassigned must be said: %q", warning)
	}
	if f.d.View(tk, f.now).Response.Deadline == nil {
		t.Fatal("the clock runs even when unassigned")
	}
	if _, err := f.d.AutoAssign(tk.ID, f.now); err == nil {
		t.Fatal("re-pick found someone who does not cover Thane")
	}
	if _, err := f.d.Assign(a.ID, "E-03", "", f.now); err == nil {
		t.Fatal("assigned to an inactive engineer")
	}
	must(f.d.AutoAssign(a.ID, f.now))
	if a.Current().Name != "Meera" {
		t.Fatal("re-pick must leave out the current engineer")
	}
}

// Review bug: an escalation sent when the response clock was at risk or
// breached read as "marked sent" later, when the resolution clock reached the
// same level, so nobody was told about the resolution.
func TestEscalationSentForOneClockDoesNotCoverTheOther(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T10:00")
	tk := f.open("2026-12-28T10:00", 1, "Powai") // response due 12:00, resolution due 18:00 (at risk 16:00)
	f.clock("2026-12-28T11:30")                  // response at risk
	must(f.d.MarkSent(must(f.d.PrepareNotice(tk.ID, "escalate-1", f.now)).ID, f.now))
	f.clock("2026-12-28T12:10") // response breached
	n := must(f.d.PrepareNotice(tk.ID, "escalate-2", f.now))
	must(f.d.MarkSent(n.ID, f.now))
	must(f.d.Respond(tk.ID, f.clock("2026-12-28T12:20"), "on site", f.now))

	f.clock("2026-12-28T16:00") // resolution at risk; the only escalations sent were about the response
	v := f.d.View(tk, f.now)
	if v.Escalation != 1 || v.Escalations[1] != "not prepared" {
		t.Fatalf("resolution at risk: esc %d, level 1 %q; want not prepared", v.Escalation, v.Escalations[1])
	}
	n1 := must(f.d.PrepareNotice(tk.ID, "escalate-1", f.now))
	if got := f.d.View(tk, f.now).Escalations[1]; got != "prepared, not marked sent" {
		t.Fatalf("after preparing one for the resolution: %q", got)
	}
	must(f.d.MarkSent(n1.ID, f.now))

	f.clock("2026-12-28T18:10") // resolution breached; the level 2 sent at 12:10 was about the response
	if v := f.d.View(tk, f.now); v.Escalation != 2 || v.Escalations[2] != "not prepared" || v.Escalations[1] != "marked sent" {
		t.Fatalf("resolution breached: esc %d, %q", v.Escalation, v.Escalations)
	}
}

func TestNoticesArePreparedNeverSent(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T10:00")
	tk := f.open("2026-12-28T10:00", 1, "Powai")
	n := must(f.d.PrepareNotice(tk.ID, "ack", f.now))
	if n.Sent != nil || n.Phone != "919820012345" || !strings.Contains(n.Text, "28 Dec 2026 12:00 IST") {
		t.Fatalf("%+v", n)
	}
	link := WaLink(n.Phone, "a b&c+d\n")
	if link != "https://wa.me/919820012345?text=a%20b%26c%2Bd%0A" {
		t.Fatal(link)
	}
	if _, err := f.d.PrepareNotice(tk.ID, "csat", f.now); err == nil {
		t.Fatal("CSAT asked before resolution")
	}
	if _, err := f.d.PrepareNotice(tk.ID, "sms-blast", f.now); err == nil {
		t.Fatal("unknown purpose")
	}
	must(f.d.PrepareNotice(tk.ID, "assign", f.now))
}

func TestScore(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T12:00")
	tk := f.open("2026-12-28T10:00", 1, "Powai")
	if _, err := f.d.RecordScore(tk.ID, Score{Score: 5, Source: "call"}, f.now); err == nil {
		t.Fatal("score before resolution")
	}
	must(f.d.Respond(tk.ID, at(t, India, "2026-12-28T11:00"), "", f.now))
	must(f.d.Resolve(tk.ID, f.now, "Replaced fuse", f.now))
	for _, s := range []Score{{Score: 0, Source: "call"}, {Score: 6, Source: "call"}, {Score: 4}} {
		if _, err := f.d.RecordScore(tk.ID, s, f.now); err == nil {
			t.Fatalf("bad score %+v accepted", s)
		}
	}
	must(f.d.RecordScore(tk.ID, Score{Score: 4, Source: "client replied on WhatsApp"}, f.now))
	if _, err := f.d.RecordScore(tk.ID, Score{Score: 5, Source: "again"}, f.now); err == nil {
		t.Fatal("score replaced")
	}
}

// Mislead 6: a correction is a new entry; the original stays and is named.
func TestCorrectionsAreVisibleAndMustSupersedeTheCurrentValue(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T13:00")
	tk := f.open("2026-12-28T10:00", 1, "Powai")
	resp := must(f.d.Respond(tk.ID, at(t, India, "2026-12-28T12:30"), "", f.now))
	if s := f.d.View(tk, f.now).Response.State; s != StateBreached {
		t.Fatal(s)
	}
	if _, err := f.d.Correct(tk.ID, "responded", at(t, India, "2026-12-28T11:45"), 0, "", f.now); err == nil {
		t.Fatal("correction without a reason")
	}
	if _, err := f.d.Correct(tk.ID, "responded", at(t, India, "2026-12-28T09:00"), 0, "typo", f.now); err == nil {
		t.Fatal("correction putting response before arrival")
	}
	c := must(f.d.Correct(tk.ID, "responded", at(t, India, "2026-12-28T11:45"), 0, "engineer's call log shows 11:45", f.now))
	if c.Correct.Supersedes != resp.Seq {
		t.Fatalf("supersedes %d, want %d", c.Correct.Supersedes, resp.Seq)
	}
	if len(tk.Corrections) != 1 || tk.Corrections[0].From == tk.Corrections[0].To {
		t.Fatalf("%+v", tk.Corrections)
	}
	if s := f.d.View(tk, f.now).Response.State; s != StateMet {
		t.Fatal(s)
	}
	// A stale correction aimed at the superseded entry is refused.
	stale := Entry{Kind: KindCorrect, Ticket: tk.ID, Correct: &Correction{Field: "responded", At: &f.now, Supersedes: resp.Seq, Reason: "x"}}
	if _, err := f.d.commit(stale, f.now); err == nil {
		t.Fatal("a correction of an already superseded value was accepted")
	}
	must(f.d.Correct(tk.ID, "priority", time.Time{}, 2, "client agreed it was P2", f.now))
	if v := f.d.View(tk, f.now); v.Priority != 2 || v.Response.Committed != 240 {
		t.Fatalf("priority correction must use the snapshot's P2 terms: %+v", v.Response)
	}
	if _, err := f.d.Correct(tk.ID, "resolved", f.now, 0, "x", f.now); err == nil {
		t.Fatal("corrected a resolution that does not exist")
	}
}

func TestVoid(t *testing.T) {
	f := newFixture(t)
	tk := f.open("2026-12-28T09:00", 1, "Powai")
	if _, err := f.d.VoidTicket(tk.ID, "", f.now); err == nil {
		t.Fatal("void without reason")
	}
	must(f.d.VoidTicket(tk.ID, "duplicate of T-0009", f.now))
	if _, err := f.d.Respond(tk.ID, f.now, "", f.now); err == nil {
		t.Fatal("recorded on a void ticket")
	}
	if len(f.d.Board(f.now)) != 0 {
		t.Fatal("void ticket on the board")
	}
}

func TestBoardWorstFirst(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T13:00")
	running := f.open("2026-12-28T12:50", 2, "Powai")
	breached := f.open("2026-12-28T10:00", 1, "Powai")
	risk := f.open("2026-12-28T11:20", 1, "Powai")
	b := f.d.Board(f.now)
	if b[0].ID != breached.ID || b[1].ID != risk.ID || b[2].ID != running.ID {
		t.Fatalf("order %s %s %s", b[0].ID, b[1].ID, b[2].ID)
	}
}

func TestPhone(t *testing.T) {
	good := map[string]string{"+91 98200 12345": "919820012345", "0063 917 123 4567": "639171234567", "(63) 917-123-4567": "639171234567", "": ""}
	for in, want := range good {
		if got, err := NormalisePhone(in); err != nil || got != want {
			t.Errorf("%q -> %q %v", in, got, err)
		}
	}
	for _, in := range []string{"98200 12345", "0917 123 4567", "91-9820-abc", "9+19820012345"} {
		if _, err := NormalisePhone(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestKey(t *testing.T) {
	if Key("Andheri East") != Key("andheri-east") || Key(" A. Rao ") != Key("a rao") || Key("Room 1") != Key("Room1") {
		t.Fatal("look-alikes differ")
	}
}

// The canonical JSON must round-trip through the indented file unchanged,
// or every chain would break the first time it was saved and opened.
func TestEntriesSurviveAFileRoundTrip(t *testing.T) {
	f := newFixture(t)
	f.clock("2026-12-28T12:00")
	tk := f.open("2026-12-28T10:00", 1, "Powai")
	must(f.d.Respond(tk.ID, at(t, India, "2026-12-28T11:00"), "on site", f.now))
	raw, err := json.MarshalIndent(f.d.Entries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	var back []Entry
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	d2, err := Replay(back)
	if err != nil {
		t.Fatal(err)
	}
	if d2.Broken != nil {
		t.Fatalf("round trip broke the chain: %+v", d2.Broken)
	}
}
