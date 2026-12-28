package desk

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// PutContract adds a contract, or a new version of one when c.ID is set. It
// also names the tickets still open under an older version: they keep the
// terms they were opened with, and the desk should know that before saving.
func (d *Desk) PutContract(c Contract, now time.Time) (Entry, []string, error) {
	if c.ID == "" {
		c.ID = fmt.Sprintf("C-%03d", len(d.contractOrder)+1)
	} else if _, ok := d.contracts[c.ID]; !ok {
		return Entry{}, nil, fmt.Errorf("there is no contract %q to change", c.ID)
	}
	c.Version = len(d.contracts[c.ID]) + 1
	c.Client = strings.TrimSpace(c.Client)
	var err error
	for _, p := range []*Contact{&c.Level1, &c.Level2} {
		p.Name = strings.TrimSpace(p.Name)
		if p.Phone, err = NormalisePhone(p.Phone); err != nil {
			return Entry{}, nil, err
		}
	}
	sort.Strings(c.Calendar.Holidays)
	e, err := d.commit(Entry{Kind: KindContract, Contract: &c}, now)
	if err != nil {
		return Entry{}, nil, err
	}
	var older []string
	for _, t := range d.Tickets() {
		if t.Open.Contract.ID == c.ID && t.Voided == nil && t.Resolved == nil && t.Open.Contract.Version < c.Version {
			older = append(older, fmt.Sprintf("%s (version %d)", t.ID, t.Open.Contract.Version))
		}
	}
	return e, older, nil
}

// PutEngineer adds an engineer, or changes one when g.ID is set.
func (d *Desk) PutEngineer(g Engineer, now time.Time) (Entry, error) {
	if g.ID == "" {
		g.ID = fmt.Sprintf("E-%02d", len(d.engineerOrder)+1)
	} else if _, ok := d.engineers[g.ID]; !ok {
		return Entry{}, fmt.Errorf("there is no engineer %q to change", g.ID)
	}
	g.Name = strings.TrimSpace(g.Name)
	var err error
	if g.Phone, err = NormalisePhone(g.Phone); err != nil {
		return Entry{}, err
	}
	var zones []string
	seen := map[string]bool{}
	for _, z := range g.Zones {
		z = strings.TrimSpace(z)
		if Key(z) == "" || seen[Key(z)] {
			continue
		}
		seen[Key(z)] = true
		zones = append(zones, z)
	}
	g.Zones = zones
	return d.commit(Entry{Kind: KindEngineer, Engineer: &g}, now)
}

// OpenRequest is what the desk types in for a new complaint.
type OpenRequest struct {
	Contract string    `json:"contract"`
	Priority int       `json:"priority"`
	Channel  string    `json:"channel"`
	Received time.Time `json:"received"`
	Site     string    `json:"site"`
	Zone     string    `json:"zone"`
	Asset    string    `json:"asset"`
	Problem  string    `json:"problem"`
	Reporter string    `json:"reporter"`
	Phone    string    `json:"phone"`
	Engineer string    `json:"engineer"` // "" with Auto set picks one; "" without Auto leaves it unassigned
	Auto     bool      `json:"auto"`
}

// OpenTicket opens a ticket with the contract's current terms copied into it,
// then assigns it. A ticket is opened even when nobody can be assigned: the
// clock has already started, and losing the complaint would be worse. The
// warning says why it is unassigned.
func (d *Desk) OpenTicket(r OpenRequest, now time.Time) (*Ticket, string, error) {
	if _, ok := d.contracts[r.Contract]; !ok {
		return nil, "", errors.New("pick the client's contract")
	}
	phone, err := NormalisePhone(r.Phone)
	if err != nil {
		return nil, "", err
	}
	o := Opening{
		Contract: d.LatestContract(r.Contract), Priority: r.Priority, Channel: r.Channel,
		Received: r.Received.UTC().Truncate(time.Second),
		Site:     strings.TrimSpace(r.Site), Zone: strings.TrimSpace(r.Zone), Asset: strings.TrimSpace(r.Asset),
		Problem: strings.TrimSpace(r.Problem), Reporter: strings.TrimSpace(r.Reporter), Phone: phone,
	}
	if r.Engineer != "" {
		g, ok := d.engineers[r.Engineer]
		if !ok || !g.Active {
			return nil, "", fmt.Errorf("engineer %q is not an active engineer", r.Engineer)
		}
	}
	id := fmt.Sprintf("T-%04d", len(d.ticketOrder)+1)
	if _, err := d.commit(Entry{Kind: KindOpen, Ticket: id, Open: &o}, now); err != nil {
		return nil, "", err
	}
	t := d.tickets[id]
	warning := ""
	switch {
	case r.Engineer != "":
		g := d.engineers[r.Engineer]
		_, err = d.commit(Entry{Kind: KindAssign, Ticket: id, Assign: &Assignment{Engineer: g.ID, Name: g.Name, Reason: "chosen by the desk"}}, now)
	case r.Auto:
		var a *Assignment
		a, warning = d.Pick(o.Zone, "")
		if a != nil {
			_, err = d.commit(Entry{Kind: KindAssign, Ticket: id, Assign: a}, now)
		}
	default:
		warning = "Left unassigned, as asked. The response clock is running."
	}
	if err != nil {
		// The ticket stays open: losing the complaint would be worse than an unassigned one.
		warning = fmt.Sprintf("Ticket %s is open but could not be assigned: %v. The response clock is running.", id, err)
	}
	return t, warning, nil
}

// Pick chooses an engineer for a zone: of the active engineers who cover it,
// the one holding the fewest open tickets, the earliest added on a tie. When
// nobody covers the zone it returns nil and says so; it never falls back to
// someone who does not cover it.
func (d *Desk) Pick(zone, except string) (*Assignment, string) {
	k := Key(zone)
	if k == "" {
		return nil, "Not assigned: no zone was given, so the tool cannot tell who covers the site. Assign by hand. The response clock is running."
	}
	var best *Engineer
	bestLoad, candidates := 0, 0
	for _, id := range d.engineerOrder {
		g := d.engineers[id]
		if !g.Active || g.ID == except {
			continue
		}
		covers := false
		for _, z := range g.Zones {
			covers = covers || Key(z) == k
		}
		if !covers {
			continue
		}
		candidates++
		load := d.openLoad(g.ID)
		if best == nil || load < bestLoad {
			gg := g
			best, bestLoad = &gg, load
		}
	}
	if best == nil {
		return nil, fmt.Sprintf("Not assigned: no active engineer covers zone %q. Assign by hand, or add the zone to an engineer. The response clock is running.", zone)
	}
	reason := fmt.Sprintf("auto: covers %s and held %d open ticket(s), the fewest of %d active engineer(s) covering it", zone, bestLoad, candidates)
	return &Assignment{Engineer: best.ID, Name: best.Name, Auto: true, Reason: reason}, ""
}

// Assign gives a ticket to an engineer chosen by the desk.
func (d *Desk) Assign(ticket, engineer, reason string, now time.Time) (Entry, error) {
	g, ok := d.engineers[engineer]
	if !ok {
		return Entry{}, fmt.Errorf("there is no engineer %q", engineer)
	}
	if strings.TrimSpace(reason) == "" {
		reason = "chosen by the desk"
	}
	return d.commit(Entry{Kind: KindAssign, Ticket: ticket, Assign: &Assignment{Engineer: g.ID, Name: g.Name, Reason: strings.TrimSpace(reason)}}, now)
}

// AutoAssign re-runs the pick for a ticket, leaving out whoever has it now.
func (d *Desk) AutoAssign(ticket string, now time.Time) (Entry, error) {
	t, ok := d.tickets[ticket]
	if !ok {
		return Entry{}, fmt.Errorf("there is no ticket %q", ticket)
	}
	except := ""
	if cur := t.Current(); cur != nil {
		except = cur.Engineer
	}
	a, warning := d.Pick(t.Open.Zone, except)
	if a == nil {
		return Entry{}, errors.New(warning)
	}
	return d.commit(Entry{Kind: KindAssign, Ticket: ticket, Assign: a}, now)
}

// Respond records the contracted response. Assigning a ticket is not a
// response; this is.
func (d *Desk) Respond(ticket string, at time.Time, note string, now time.Time) (Entry, error) {
	return d.commit(Entry{Kind: KindRespond, Ticket: ticket, Stamp: &Stamp{At: at.UTC().Truncate(time.Second), Note: strings.TrimSpace(note)}}, now)
}

// Resolve records the fix.
func (d *Desk) Resolve(ticket string, at time.Time, fix string, now time.Time) (Entry, error) {
	return d.commit(Entry{Kind: KindResolve, Ticket: ticket, Stamp: &Stamp{At: at.UTC().Truncate(time.Second), Note: strings.TrimSpace(fix)}}, now)
}

// RecordScore records the client's satisfaction score.
func (d *Desk) RecordScore(ticket string, s Score, now time.Time) (Entry, error) {
	s.Comment, s.Source = strings.TrimSpace(s.Comment), strings.TrimSpace(s.Source)
	return d.commit(Entry{Kind: KindCSAT, Ticket: ticket, Score: &s}, now)
}

// Correct replaces the current value of one field with a new entry that
// names the entry it supersedes.
func (d *Desk) Correct(ticket, field string, at time.Time, priority int, reason string, now time.Time) (Entry, error) {
	t, ok := d.tickets[ticket]
	if !ok {
		return Entry{}, fmt.Errorf("there is no ticket %q", ticket)
	}
	c := Correction{Field: field, Supersedes: t.holders[field], Reason: strings.TrimSpace(reason)}
	if field == "priority" {
		c.Priority = priority
	} else {
		at = at.UTC().Truncate(time.Second)
		c.At = &at
	}
	return d.commit(Entry{Kind: KindCorrect, Ticket: ticket, Correct: &c}, now)
}

// VoidTicket takes a duplicate or mistaken ticket out of the report.
func (d *Desk) VoidTicket(ticket, reason string, now time.Time) (Entry, error) {
	return d.commit(Entry{Kind: KindVoid, Ticket: ticket, Void: &Void{Reason: strings.TrimSpace(reason)}}, now)
}

// MarkSent records that the desk says it sent a prepared message.
func (d *Desk) MarkSent(notice string, now time.Time) (Entry, error) {
	return d.commit(Entry{Kind: KindNoticeSent, NoticeSent: notice}, now)
}
