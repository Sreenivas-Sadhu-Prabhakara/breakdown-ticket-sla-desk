package desk

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Tally counts one kind of clock across tickets.
type Tally struct {
	Met          int    `json:"met"`
	Breached     int    `json:"breached"`     // includes OpenBreached
	OpenBreached int    `json:"openBreached"` // not done yet and already past due: counted as breached
	Pending      int    `json:"pending"`      // not done and not yet due: left out of the percentage
	NoSLA        int    `json:"noSla"`        // no commitment for that priority: left out of the percentage
	Percent      string `json:"percent"`      // met / (met + breached), rounded down to 0.1; "" when nothing is judged
}

func (t *Tally) add(k Clock) {
	switch k.State {
	case StateMet:
		t.Met++
	case StateBreached:
		t.Breached++
		if k.Stopped == nil {
			t.OpenBreached++
		}
	case StateRunning, StateAtRisk:
		t.Pending++
	case StateNone:
		t.NoSLA++
	}
}

// Percent is met over judged, in tenths of a per cent, rounded DOWN, so that
// 999 met out of 1000 shows 99.9 and never rounds up to a clean 100.0.
func Percent(met, judged int) string {
	if judged == 0 {
		return ""
	}
	tenths := met * 1000 / judged
	return fmt.Sprintf("%d.%d", tenths/10, tenths%10)
}

func (t *Tally) finish() { t.Percent = Percent(t.Met, t.Met+t.Breached) }

// ClientReport is one client's SLA adherence over a period.
type ClientReport struct {
	Contract   string      `json:"contract"`
	Client     string      `json:"client"`
	Versions   []int       `json:"versions"` // contract versions the tickets were opened under
	Tickets    int         `json:"tickets"`  // not counting voided
	Voided     int         `json:"voided"`
	Response   Tally       `json:"response"`
	Resolution Tally       `json:"resolution"`
	ByPriority [4][2]Tally `json:"byPriority"` // [P1..P4][response, resolution]
	Scored     int         `json:"scored"`
	ScoreSum   int         `json:"scoreSum"`
	ScoreAvg   string      `json:"scoreAvg"` // two decimals, rounded down; "" when nobody scored
	Unscored   int         `json:"unscored"` // resolved tickets with no score
	LateLogged int         `json:"lateLogged"`
	Corrected  int         `json:"corrected"` // tickets carrying at least one correction
	Rows       []View      `json:"rows"`
}

// Report is the adherence of each client's tickets that arrived between from
// and to inclusive, each day read in that contract's zone, judged at now.
type Report struct {
	From    string         `json:"from"`
	To      string         `json:"to"`
	AsOf    time.Time      `json:"asOf"`
	Clients []ClientReport `json:"clients"`
	HeadSeq int            `json:"headSeq"`
	Head    string         `json:"head"`
	Broken  *Break         `json:"broken,omitempty"`
}

// BuildReport works out the report. contract "" means every client.
func (d *Desk) BuildReport(contract, from, to string, now time.Time) (Report, error) {
	f, err := time.Parse("2006-01-02", from)
	if err != nil {
		return Report{}, fmt.Errorf("from %q is not a date YYYY-MM-DD", from)
	}
	u, err := time.Parse("2006-01-02", to)
	if err != nil {
		return Report{}, fmt.Errorf("to %q is not a date YYYY-MM-DD", to)
	}
	if u.Before(f) {
		return Report{}, fmt.Errorf("the period ends (%s) before it starts (%s)", to, from)
	}
	if contract != "" {
		if _, ok := d.contracts[contract]; !ok {
			return Report{}, fmt.Errorf("there is no contract %q", contract)
		}
	}
	r := Report{From: from, To: to, AsOf: now.UTC().Truncate(time.Second), Clients: []ClientReport{}, Broken: d.Broken}
	r.HeadSeq, r.Head = d.Head()
	for _, id := range d.contractOrder {
		if contract != "" && id != contract {
			continue
		}
		latest := d.LatestContract(id)
		cr := ClientReport{Contract: id, Client: latest.Client, Versions: []int{}, Rows: []View{}}
		seen := map[int]bool{}
		for _, t := range d.Tickets() {
			if t.Open.Contract.ID != id {
				continue
			}
			loc, err := t.Open.Contract.Calendar.Zone.Location()
			if err != nil {
				return Report{}, err
			}
			day := t.Received.In(loc).Format("2006-01-02")
			if day < from || day > to {
				continue
			}
			v := d.View(t, now)
			cr.Rows = append(cr.Rows, v)
			if t.Voided != nil {
				cr.Voided++
				continue
			}
			cr.Tickets++
			if !seen[v.Version] {
				seen[v.Version] = true
				cr.Versions = append(cr.Versions, v.Version)
			}
			cr.Response.add(v.Response)
			cr.Resolution.add(v.Resolution)
			cr.ByPriority[t.Priority-1][0].add(v.Response)
			cr.ByPriority[t.Priority-1][1].add(v.Resolution)
			if t.Score != nil {
				cr.Scored++
				cr.ScoreSum += t.Score.Score
			} else if t.Resolved != nil {
				cr.Unscored++
			}
			if v.LateLogged {
				cr.LateLogged++
			}
			if len(t.Corrections) > 0 {
				cr.Corrected++
			}
		}
		cr.Response.finish()
		cr.Resolution.finish()
		for p := range cr.ByPriority {
			cr.ByPriority[p][0].finish()
			cr.ByPriority[p][1].finish()
		}
		if cr.Scored > 0 {
			h := cr.ScoreSum * 100 / cr.Scored
			cr.ScoreAvg = fmt.Sprintf("%d.%02d", h/100, h%100)
		}
		r.Clients = append(r.Clients, cr)
	}
	return r, nil
}

// cell guards a CSV cell against being run as a formula by a spreadsheet.
func cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// WriteCSV writes one row per ticket in the report. The reporter's phone
// number is left out: the file is made to be handed to the client.
func (r Report) WriteCSV(w io.Writer) error {
	out := csv.NewWriter(w)
	_ = out.Write([]string{"contract", "client", "contract_version", "ticket", "priority", "channel", "site", "problem",
		"received_local", "recorded_local", "logged_after_min", "response_due", "responded", "response_state",
		"resolution_due", "resolved", "resolution_state", "late_by_wall_clock_min_response", "late_by_wall_clock_min_resolution",
		"engineer", "csat", "corrections", "void_reason", "zone"})
	for _, c := range r.Clients {
		for _, v := range c.Rows {
			z := v.Zone
			at := func(t *time.Time) string {
				if t == nil {
					return ""
				}
				return Local(*t, z)
			}
			engineer, score, void := "", "", ""
			if cur := v.Current(); cur != nil {
				engineer = cur.Name
			}
			if v.Score != nil {
				score = strconv.Itoa(v.Score.Score)
			}
			if v.Voided != nil {
				void = v.Voided.Reason
			}
			received := v.Received
			_ = out.Write([]string{cell(c.Contract), cell(c.Client), strconv.Itoa(v.Version), v.ID, fmt.Sprintf("P%d", v.Priority),
				v.Ticket.Open.Channel, cell(v.Ticket.Open.Site), cell(v.Ticket.Open.Problem),
				Local(received, z), Local(v.Recorded, z), strconv.Itoa(v.LogDelayMin),
				at(v.Response.Deadline), at(v.Responded), v.Response.State,
				at(v.Resolution.Deadline), at(v.Resolved), v.Resolution.State,
				strconv.Itoa(v.Response.LateBy), strconv.Itoa(v.Resolution.LateBy),
				cell(engineer), score, strconv.Itoa(len(v.Corrections)), cell(void), z.Label()})
		}
	}
	out.Flush()
	return out.Error()
}
