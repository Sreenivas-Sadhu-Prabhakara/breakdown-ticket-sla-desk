package desk

import (
	"sort"
	"time"
)

// Clock states.
const (
	StateNone     = "none"     // the contract makes no commitment of this kind for this priority
	StateRunning  = "running"  // not done, not yet at the at-risk point
	StateAtRisk   = "at-risk"  // not done, past the at-risk point, not yet due
	StateBreached = "breached" // done late, or not done and already past due
	StateMet      = "met"      // done at or before the due time
	StateVoid     = "void"     // the ticket was voided
)

// LateLogMinutes is this tool's own threshold for calling a ticket "logged
// late": the complaint was typed in more than this long after it arrived. It
// is a prompt to look, not a rule from any contract.
const LateLogMinutes = 30

// Clock is one SLA clock on one ticket at one moment.
type Clock struct {
	Committed int        `json:"committed"` // covered minutes promised; 0 = none
	Deadline  *time.Time `json:"deadline,omitempty"`
	Stopped   *time.Time `json:"stopped,omitempty"`
	State     string     `json:"state"`
	UsedMin   int        `json:"usedMin"` // covered minutes from arrival to the stop, or to now
	LeftMin   int        `json:"leftMin"` // covered minutes left before due, while running
	LateBy    int        `json:"lateBy"`  // wall-clock minutes past due, when breached
	Error     string     `json:"error,omitempty"`
	riskAt    time.Time  // while not done and at risk or breached: when the at-risk point was reached
}

// clock works out one clock. The rule for met is: the stop happened at or
// before the due time, the due time being the first moment at which the
// covered time since arrival reaches the commitment. A response stamped after
// closing on a day whose due time was the closing time is therefore late.
func clock(cal Calendar, received time.Time, committed int, stopped *time.Time, atRiskPct int, now time.Time) Clock {
	c := Clock{Committed: committed, Stopped: stopped}
	if committed == 0 {
		c.State = StateNone
		return c
	}
	due, err := cal.Deadline(received, time.Duration(committed)*time.Minute)
	if err != nil {
		// A clock that cannot be worked out must not read as fine.
		c.State, c.Error = StateBreached, err.Error()
		return c
	}
	c.Deadline = &due
	end := now
	if stopped != nil {
		end = *stopped
	}
	c.UsedMin = int(cal.Covered(received, end) / time.Minute)
	switch {
	case end.After(due):
		c.State = StateBreached
		c.LateBy = int(end.Sub(due) / time.Minute)
	case stopped != nil:
		c.State = StateMet
	default:
		c.LeftMin = int(cal.Covered(now, due) / time.Minute)
		if cal.Covered(received, now)*100 >= time.Duration(committed)*time.Minute*time.Duration(atRiskPct) {
			c.State = StateAtRisk
		} else {
			c.State = StateRunning
		}
	}
	if stopped == nil && (c.State == StateAtRisk || c.State == StateBreached) {
		c.riskAt, _ = cal.Deadline(received, time.Duration(committed)*time.Minute*time.Duration(atRiskPct)/100)
	}
	return c
}

// View is a ticket with its clocks worked out at a moment.
type View struct {
	*Ticket
	Client      string        `json:"client"`
	Version     int           `json:"version"`
	Zone        Zone          `json:"zone"`
	ZoneLabel   string        `json:"zoneLabel"`
	Response    Clock         `json:"responseClock"`
	Resolution  Clock         `json:"resolutionClock"`
	LogDelayMin int           `json:"logDelayMin"`
	LateLogged  bool          `json:"lateLogged"`
	Escalation  int           `json:"escalation"` // 0, 1 (at risk) or 2 (breached), from clocks still running
	Escalations [3]string     `json:"escalations"`
	NoticeList  []NoticeState `json:"noticeList"`
	IsOpen      bool          `json:"isOpen"`
	Rank        int           `json:"-"`
}

// View works out a ticket's clocks at now.
func (d *Desk) View(t *Ticket, now time.Time) View {
	c := t.Open.Contract
	v := View{Ticket: t, Client: c.Client, Version: c.Version, Zone: c.Calendar.Zone, ZoneLabel: c.Calendar.Zone.Label(),
		NoticeList: d.TicketNotices(t)}
	v.LogDelayMin = int(t.Recorded.Sub(t.Received) / time.Minute)
	v.LateLogged = v.LogDelayMin > LateLogMinutes
	if t.Voided != nil {
		v.Response, v.Resolution = Clock{State: StateVoid}, Clock{State: StateVoid}
		return v
	}
	terms := t.Terms()
	v.Response = clock(c.Calendar, t.Received, terms.Response, t.Responded, c.AtRiskPct, now)
	v.Resolution = clock(c.Calendar, t.Received, terms.Resolution, t.Resolved, c.AtRiskPct, now)
	v.IsOpen = t.Resolved == nil
	for _, k := range []Clock{v.Response, v.Resolution} {
		if k.Stopped != nil {
			continue
		}
		switch k.State {
		case StateBreached:
			v.Escalation = 2
		case StateAtRisk:
			if v.Escalation < 1 {
				v.Escalation = 1
			}
		}
	}
	for level := 1; level <= 2; level++ {
		// A message counts only if prepared once every clock now at this
		// level had reached it: one sent about the response does not cover
		// the resolution reaching the same level later.
		var since time.Time
		for _, k := range []Clock{v.Response, v.Resolution} {
			reached := k.riskAt
			if level == 2 && k.Deadline != nil {
				reached = *k.Deadline
			}
			if k.Stopped == nil && (k.State == StateBreached || (level == 1 && k.State == StateAtRisk)) && reached.After(since) {
				since = reached
			}
		}
		v.Escalations[level] = "not prepared"
		for _, n := range v.NoticeList {
			if n.Purpose != escalatePurpose(level) || n.Prepared.Before(since.Truncate(time.Second)) {
				continue
			}
			if n.Sent != nil {
				v.Escalations[level] = "marked sent"
				break
			}
			v.Escalations[level] = "prepared, not marked sent"
		}
	}
	rank := map[string]int{StateBreached: 0, StateAtRisk: 1, StateRunning: 2, StateMet: 3, StateNone: 4}
	v.Rank = rank[v.Response.State]
	if r := rank[v.Resolution.State]; r < v.Rank {
		v.Rank = r
	}
	return v
}

func escalatePurpose(level int) string {
	if level == 1 {
		return "escalate-1"
	}
	return "escalate-2"
}

// Board is every open ticket, worst first: breached, then at risk, then by
// the soonest due time.
func (d *Desk) Board(now time.Time) []View {
	out := []View{}
	for _, t := range d.Tickets() {
		if t.Voided != nil || t.Resolved != nil {
			continue
		}
		out = append(out, d.View(t, now))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Rank != out[j].Rank {
			return out[i].Rank < out[j].Rank
		}
		return soonest(out[i]).Before(soonest(out[j]))
	})
	return out
}

func soonest(v View) time.Time {
	far := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	best := far
	for _, k := range []Clock{v.Response, v.Resolution} {
		if k.Stopped == nil && k.Deadline != nil && k.Deadline.Before(best) {
			best = *k.Deadline
		}
	}
	return best
}
