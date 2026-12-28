package desk

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// Skew is how far ahead of the tool's own clock a stated time may be, to
// allow for a phone and a laptop that disagree by a minute.
const Skew = 2 * time.Minute

// Channels a complaint can arrive by. The tool receives none of them itself:
// the desk types in what arrived.
var Channels = []string{"whatsapp", "call", "missed-call", "sms", "email", "web-form", "walk-in"}

// Desk is the state derived by replaying the log. Nothing in it is stored on
// its own; it is rebuilt from Entries every time the file is opened.
type Desk struct {
	Entries []Entry

	contracts     map[string][]Contract
	contractOrder []string
	engineers     map[string]Engineer
	engineerOrder []string
	tickets       map[string]*Ticket
	ticketOrder   []string
	notices       map[string]*NoticeState
	noticeOrder   []string

	// Broken is where the hash chain stops verifying, or nil.
	Broken *Break
}

// Ticket is one breakdown as the log currently says it stands.
type Ticket struct {
	ID          string         `json:"id"`
	OpenSeq     int            `json:"openSeq"`
	Recorded    time.Time      `json:"recorded"`
	Open        Opening        `json:"open"`
	Priority    int            `json:"priority"`
	Received    time.Time      `json:"received"`
	Responded   *time.Time     `json:"responded,omitempty"`
	Response    string         `json:"responseNote,omitempty"`
	Resolved    *time.Time     `json:"resolved,omitempty"`
	Fix         string         `json:"fix,omitempty"`
	Assignments []Assigned     `json:"assignments"`
	Score       *Score         `json:"score,omitempty"`
	Voided      *Void          `json:"voided,omitempty"`
	Corrections []Corrected    `json:"corrections"`
	Notices     []string       `json:"notices"`
	holders     map[string]int // field -> seq of the entry holding its current value
}

// Assigned is one assignment with when it was made.
type Assigned struct {
	Assignment
	Seq      int       `json:"seq"`
	Recorded time.Time `json:"recorded"`
}

// Corrected is a correction as shown beside the ticket: what it was, what it
// became, why, and when the correction itself was written.
type Corrected struct {
	Seq        int       `json:"seq"`
	Recorded   time.Time `json:"recorded"`
	Field      string    `json:"field"`
	From       string    `json:"from"`
	To         string    `json:"to"`
	Reason     string    `json:"reason"`
	Supersedes int       `json:"supersedes"`
}

// NoticeState is a prepared message and whether the desk has said it sent it.
type NoticeState struct {
	Notice
	Ticket   string     `json:"ticket"`
	Seq      int        `json:"seq"`
	Prepared time.Time  `json:"prepared"`
	Sent     *time.Time `json:"sent,omitempty"` // when the desk marked it sent; the tool cannot know more
}

// New is an empty desk.
func New() *Desk {
	return &Desk{
		contracts: map[string][]Contract{},
		engineers: map[string]Engineer{},
		tickets:   map[string]*Ticket{},
		notices:   map[string]*NoticeState{},
	}
}

// Replay rebuilds the desk from a log. An entry that does not make sense
// against what came before it stops the replay: a log that cannot be replayed
// is damaged, and opening it as if it were fine would hide that.
func Replay(entries []Entry) (*Desk, error) {
	d := New()
	d.Broken = Verify(entries)
	for i, e := range entries {
		if err := d.apply(e); err != nil {
			return nil, fmt.Errorf("entry %d (%s) cannot be replayed: %w", i+1, e.Kind, err)
		}
		d.Entries = append(d.Entries, e)
	}
	return d, nil
}

// Head is the last entry's hash and number. Writing it into a report given
// to the client lets anyone later check the log has not been rewritten since.
func (d *Desk) Head() (int, string) {
	if len(d.Entries) == 0 {
		return 0, ""
	}
	last := d.Entries[len(d.Entries)-1]
	return last.Seq, last.Hash
}

// commit hashes, applies and appends one entry. Nothing is appended if the
// entry does not apply.
func (d *Desk) commit(e Entry, now time.Time) (Entry, error) {
	if d.Broken != nil {
		return Entry{}, fmt.Errorf("the log fails its integrity check at entry %d (%s); nothing more can be added until the file is restored from a good copy", d.Broken.Seq, d.Broken.Reason)
	}
	e.V = EntryVersion
	e.Seq = len(d.Entries) + 1
	e.Recorded = now.UTC().Truncate(time.Second)
	_, e.Prev = d.Head()
	h, err := ComputeHash(e)
	if err != nil {
		return Entry{}, err
	}
	e.Hash = h
	if err := d.apply(e); err != nil {
		return Entry{}, err
	}
	d.Entries = append(d.Entries, e)
	return e, nil
}

// Key folds case, spaces and punctuation away, so "Andheri East",
// "andheri-east" and "AndheriEast" are one zone and one client.
func Key(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// NormalisePhone keeps the digits of a phone number with its country code,
// in the form a wa.me link needs. A number without a country code is refused
// rather than guessed.
func NormalisePhone(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '(' || r == ')' || r == '.':
		case r == '+' && b.Len() == 0:
		default:
			return "", fmt.Errorf("phone %q has a character that is not a digit", raw)
		}
	}
	digits := strings.TrimPrefix(b.String(), "00")
	if strings.HasPrefix(digits, "0") {
		return "", fmt.Errorf("phone %q: drop the leading 0 and put the country code first (91 for India, 63 for the Philippines)", raw)
	}
	if len(digits) < 11 || len(digits) > 15 {
		return "", fmt.Errorf("phone %q: give the full number with its country code, for example 91 98200 12345 or 63 917 123 4567", raw)
	}
	return digits, nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// apply checks one entry against the state so far and folds it in.
func (d *Desk) apply(e Entry) error {
	if e.Seq != len(d.Entries)+1 {
		return fmt.Errorf("it is numbered %d but follows entry %d", e.Seq, len(d.Entries))
	}
	switch e.Kind {
	case KindContract:
		return d.applyContract(e)
	case KindEngineer:
		return d.applyEngineer(e)
	case KindOpen:
		return d.applyOpen(e)
	case KindNoticeSent:
		n, ok := d.notices[e.NoticeSent]
		if !ok {
			return fmt.Errorf("there is no prepared message %q", e.NoticeSent)
		}
		if n.Sent != nil {
			return fmt.Errorf("message %s is already marked sent", n.ID)
		}
		at := e.Recorded
		n.Sent = &at
		return nil
	}
	t, ok := d.tickets[e.Ticket]
	if !ok {
		return fmt.Errorf("there is no ticket %q", e.Ticket)
	}
	if t.Voided != nil {
		return fmt.Errorf("ticket %s was voided (%s); nothing more can be recorded on it", t.ID, t.Voided.Reason)
	}
	switch e.Kind {
	case KindAssign:
		return d.applyAssign(t, e)
	case KindRespond, KindResolve:
		return applyStamp(t, e)
	case KindCSAT:
		s := e.Score
		if s == nil {
			return errors.New("no score")
		}
		if t.Resolved == nil {
			return fmt.Errorf("ticket %s is not resolved yet; ask for a score once it is", t.ID)
		}
		if t.Score != nil {
			return fmt.Errorf("ticket %s already has a score of %d", t.ID, t.Score.Score)
		}
		if s.Score < 1 || s.Score > 5 {
			return fmt.Errorf("a score is a whole number from 1 to 5, not %d", s.Score)
		}
		if strings.TrimSpace(s.Source) == "" {
			return errors.New("say how the score was obtained (for example: client replied on WhatsApp)")
		}
		t.Score = s
		return nil
	case KindCorrect:
		return applyCorrect(t, e)
	case KindVoid:
		if e.Void == nil || strings.TrimSpace(e.Void.Reason) == "" {
			return errors.New("say why the ticket is void (for example: duplicate of T-0012)")
		}
		t.Voided = e.Void
		return nil
	case KindNotice:
		n := e.Notice
		if n == nil || n.ID == "" || n.Text == "" {
			return errors.New("empty message")
		}
		if _, dup := d.notices[n.ID]; dup {
			return fmt.Errorf("message %s already exists", n.ID)
		}
		d.notices[n.ID] = &NoticeState{Notice: *n, Ticket: t.ID, Seq: e.Seq, Prepared: e.Recorded}
		d.noticeOrder = append(d.noticeOrder, n.ID)
		t.Notices = append(t.Notices, n.ID)
		return nil
	}
	return fmt.Errorf("unknown kind of entry %q", e.Kind)
}

func (d *Desk) applyContract(e Entry) error {
	c := e.Contract
	if c == nil {
		return errors.New("no contract")
	}
	if strings.TrimSpace(c.Client) == "" {
		return errors.New("a contract needs the client's name")
	}
	versions := d.contracts[c.ID]
	if c.Version != len(versions)+1 {
		return fmt.Errorf("contract %s version %d does not follow version %d", c.ID, c.Version, len(versions))
	}
	for _, id := range d.contractOrder {
		other := d.LatestContract(id)
		if id != c.ID && Key(other.Client) == Key(c.Client) {
			return fmt.Errorf("client %q looks the same as %q on contract %s; edit that contract instead of adding a second one", c.Client, other.Client, id)
		}
	}
	if err := c.Calendar.Validate(); err != nil {
		return err
	}
	committed := false
	for i, t := range c.Terms {
		if t.Response < 0 || t.Resolution < 0 {
			return fmt.Errorf("P%d: a time cannot be negative", i+1)
		}
		if t.Response > 0 && t.Resolution > 0 && t.Resolution < t.Response {
			return fmt.Errorf("P%d: resolution (%s) is shorter than response (%s); check the contract", i+1, HHMM(t.Resolution), HHMM(t.Response))
		}
		committed = committed || t.Response > 0 || t.Resolution > 0
	}
	if !committed {
		return errors.New("the contract states no response or resolution time for any priority")
	}
	if c.AtRiskPct < 1 || c.AtRiskPct > 99 {
		return fmt.Errorf("the at-risk point must be 1 to 99 per cent of the SLA, not %d", c.AtRiskPct)
	}
	if len(versions) == 0 {
		d.contractOrder = append(d.contractOrder, c.ID)
	}
	d.contracts[c.ID] = append(versions, *c)
	return nil
}

func (d *Desk) applyEngineer(e Entry) error {
	g := e.Engineer
	if g == nil || g.ID == "" {
		return errors.New("no engineer")
	}
	if strings.TrimSpace(g.Name) == "" {
		return errors.New("an engineer needs a name")
	}
	if len(g.Zones) == 0 {
		return errors.New("give the engineer at least one zone they cover")
	}
	for _, id := range d.engineerOrder {
		if id != g.ID && Key(d.engineers[id].Name) == Key(g.Name) {
			return fmt.Errorf("engineer %q looks the same as %q (%s); edit that one instead", g.Name, d.engineers[id].Name, id)
		}
	}
	if _, ok := d.engineers[g.ID]; !ok {
		d.engineerOrder = append(d.engineerOrder, g.ID)
	}
	d.engineers[g.ID] = *g
	return nil
}

func (d *Desk) applyOpen(e Entry) error {
	o := e.Open
	if o == nil || e.Ticket == "" {
		return errors.New("no ticket")
	}
	if _, dup := d.tickets[e.Ticket]; dup {
		return fmt.Errorf("ticket %s already exists", e.Ticket)
	}
	if _, ok := d.contracts[o.Contract.ID]; !ok {
		return fmt.Errorf("there is no contract %q", o.Contract.ID)
	}
	if o.Priority < 1 || o.Priority > 4 {
		return fmt.Errorf("priority must be P1 to P4, not %d", o.Priority)
	}
	if !contains(Channels, o.Channel) {
		return fmt.Errorf("channel %q is not one of %s", o.Channel, strings.Join(Channels, ", "))
	}
	if o.Received.IsZero() {
		return errors.New("say when the complaint arrived: the SLA clock starts then, not when it is typed in")
	}
	if o.Received.After(e.Recorded.Add(Skew)) {
		return errors.New("the complaint cannot have arrived after the moment it is being recorded")
	}
	if strings.TrimSpace(o.Site) == "" || strings.TrimSpace(o.Problem) == "" {
		return errors.New("a ticket needs the site and what is broken")
	}
	t := &Ticket{
		ID: e.Ticket, OpenSeq: e.Seq, Recorded: e.Recorded, Open: *o,
		Priority: o.Priority, Received: o.Received,
		Assignments: []Assigned{}, Corrections: []Corrected{}, Notices: []string{},
		holders: map[string]int{"received": e.Seq, "priority": e.Seq},
	}
	d.tickets[t.ID] = t
	d.ticketOrder = append(d.ticketOrder, t.ID)
	return nil
}

func (d *Desk) applyAssign(t *Ticket, e Entry) error {
	a := e.Assign
	if a == nil {
		return errors.New("no assignment")
	}
	g, ok := d.engineers[a.Engineer]
	if !ok {
		return fmt.Errorf("there is no engineer %q", a.Engineer)
	}
	if !g.Active {
		return fmt.Errorf("%s is marked inactive", g.Name)
	}
	if t.Resolved != nil {
		return fmt.Errorf("ticket %s is already resolved", t.ID)
	}
	if cur := t.Current(); cur != nil && cur.Engineer == a.Engineer {
		return fmt.Errorf("ticket %s is already with %s", t.ID, g.Name)
	}
	t.Assignments = append(t.Assignments, Assigned{Assignment: *a, Seq: e.Seq, Recorded: e.Recorded})
	return nil
}

func applyStamp(t *Ticket, e Entry) error {
	s := e.Stamp
	if s == nil || s.At.IsZero() {
		return errors.New("say when it happened")
	}
	if s.At.After(e.Recorded.Add(Skew)) {
		return errors.New("that time is in the future")
	}
	if e.Kind == KindRespond {
		if t.Responded != nil {
			return fmt.Errorf("ticket %s already has a response; use a correction to change its time", t.ID)
		}
		if s.At.Before(t.Received) {
			return errors.New("the response cannot come before the complaint arrived")
		}
		at := s.At
		t.Responded, t.Response = &at, s.Note
		t.holders["responded"] = e.Seq
		return nil
	}
	if t.Responded == nil {
		return fmt.Errorf("record the response on ticket %s first; if the engineer responded and fixed it in one visit, record both", t.ID)
	}
	if t.Resolved != nil {
		return fmt.Errorf("ticket %s is already resolved; use a correction to change the time", t.ID)
	}
	if s.At.Before(*t.Responded) {
		return errors.New("the fix cannot come before the response")
	}
	if strings.TrimSpace(s.Note) == "" {
		return errors.New("say what was done to fix it")
	}
	at := s.At
	t.Resolved, t.Fix = &at, s.Note
	t.holders["resolved"] = e.Seq
	return nil
}

func applyCorrect(t *Ticket, e Entry) error {
	c := e.Correct
	if c == nil {
		return errors.New("no correction")
	}
	if strings.TrimSpace(c.Reason) == "" {
		return errors.New("a correction needs its reason")
	}
	holder, ok := t.holders[c.Field]
	if !ok {
		return fmt.Errorf("ticket %s has no %q value to correct", t.ID, c.Field)
	}
	if c.Supersedes != holder {
		return fmt.Errorf("entry %d no longer holds the %s of %s (entry %d does); correct the current value", c.Supersedes, c.Field, t.ID, holder)
	}
	row := Corrected{Seq: e.Seq, Recorded: e.Recorded, Field: c.Field, Reason: c.Reason, Supersedes: c.Supersedes}
	if c.Field == "priority" {
		if c.Priority < 1 || c.Priority > 4 || c.Priority == t.Priority {
			return fmt.Errorf("the new priority must be P1 to P4 and differ from P%d", t.Priority)
		}
		row.From, row.To = fmt.Sprintf("P%d", t.Priority), fmt.Sprintf("P%d", c.Priority)
		t.Priority = c.Priority
	} else {
		if c.At == nil || c.At.IsZero() {
			return errors.New("give the corrected time")
		}
		if c.At.After(e.Recorded.Add(Skew)) {
			return errors.New("the corrected time is in the future")
		}
		received, responded, resolved := t.Received, t.Responded, t.Resolved
		var old time.Time
		at := *c.At
		switch c.Field {
		case "received":
			old, received = t.Received, at
		case "responded":
			old, responded = *t.Responded, &at
		case "resolved":
			old, resolved = *t.Resolved, &at
		}
		if responded != nil && responded.Before(received) {
			return errors.New("after this correction the response would come before the complaint")
		}
		if resolved != nil && responded != nil && resolved.Before(*responded) {
			return errors.New("after this correction the fix would come before the response")
		}
		if at.Equal(old) {
			return errors.New("the corrected time is the same as the recorded one")
		}
		row.From, row.To = old.UTC().Format(time.RFC3339), at.UTC().Format(time.RFC3339)
		t.Received, t.Responded, t.Resolved = received, responded, resolved
	}
	t.holders[c.Field] = e.Seq
	t.Corrections = append(t.Corrections, row)
	return nil
}

// Current is the engineer the ticket is with now, or nil.
func (t *Ticket) Current() *Assigned {
	if len(t.Assignments) == 0 {
		return nil
	}
	return &t.Assignments[len(t.Assignments)-1]
}

// Terms is what this ticket was promised, read from the contract copied in
// when it was opened, at its current priority.
func (t *Ticket) Terms() Terms { return t.Open.Contract.Terms[t.Priority-1] }

// Holder is the seq of the entry that holds a field's current value, for the
// interface to name in a correction.
func (t *Ticket) Holder(field string) int { return t.holders[field] }

// ---------- reads ----------

// LatestContract is a contract at its newest version.
func (d *Desk) LatestContract(id string) Contract {
	v := d.contracts[id]
	if len(v) == 0 {
		return Contract{}
	}
	return v[len(v)-1]
}

// Contracts are every contract at its newest version, in the order added.
func (d *Desk) Contracts() []Contract {
	out := []Contract{}
	for _, id := range d.contractOrder {
		out = append(out, d.LatestContract(id))
	}
	return out
}

// ContractVersions lists every version of a contract, oldest first.
func (d *Desk) ContractVersions(id string) []Contract {
	return append([]Contract{}, d.contracts[id]...)
}

// Engineers in the order added.
func (d *Desk) Engineers() []Engineer {
	out := []Engineer{}
	for _, id := range d.engineerOrder {
		out = append(out, d.engineers[id])
	}
	return out
}

// Engineer by id.
func (d *Desk) Engineer(id string) (Engineer, bool) { g, ok := d.engineers[id]; return g, ok }

// Tickets in the order opened.
func (d *Desk) Tickets() []*Ticket {
	out := []*Ticket{}
	for _, id := range d.ticketOrder {
		out = append(out, d.tickets[id])
	}
	return out
}

// Ticket by id.
func (d *Desk) Ticket(id string) (*Ticket, bool) { t, ok := d.tickets[id]; return t, ok }

// Notice by id.
func (d *Desk) Notice(id string) (*NoticeState, bool) { n, ok := d.notices[id]; return n, ok }

// Notices for one ticket, oldest first.
func (d *Desk) TicketNotices(t *Ticket) []NoticeState {
	out := []NoticeState{}
	for _, id := range t.Notices {
		out = append(out, *d.notices[id])
	}
	return out
}

// openLoad counts the unresolved, unvoided tickets an engineer holds now.
func (d *Desk) openLoad(engineer string) int {
	n := 0
	for _, t := range d.tickets {
		if t.Voided != nil || t.Resolved != nil {
			continue
		}
		if cur := t.Current(); cur != nil && cur.Engineer == engineer {
			n++
		}
	}
	return n
}
