package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/sreenivas-sadhu-prabhakara/breakdown-ticket-sla-desk/internal/desk"
)

// maxBodyBytes caps every request body; the interface never sends much.
const maxBodyBytes = 1 << 20

// Server wires the local web interface and the JSON API over one Store.
// Everything is same-origin on the loopback address; nothing leaves it.
type Server struct {
	store *Store
	ui    fs.FS
	mux   *http.ServeMux
	now   func() time.Time // the tool's clock; tests replace it
}

// NewServer builds the router.
func NewServer(store *Store, ui fs.FS) *Server {
	s := &Server{store: store, ui: ui, mux: http.NewServeMux(), now: time.Now}
	s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	// A page in another tab cannot post here: a write must carry the JSON
	// content type, which a cross-site form cannot send without a preflight.
	if r.Method == http.MethodPost && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, errors.New("send JSON"))
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.Handle("GET /", http.FileServerFS(s.ui))
	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("GET /api/board", s.handleBoard)
	s.mux.HandleFunc("GET /api/ticket", s.handleTicket)
	s.mux.HandleFunc("GET /api/report", s.handleReport)
	s.mux.HandleFunc("GET /api/report.csv", s.handleReportCSV)
	s.mux.HandleFunc("GET /api/verify", s.handleVerify)

	s.mux.HandleFunc("POST /api/contract", s.handleContract)
	s.mux.HandleFunc("POST /api/engineer", s.handleEngineer)
	s.mux.HandleFunc("POST /api/ticket", s.handleOpen)
	s.mux.HandleFunc("POST /api/assign", s.handleAssign)
	s.mux.HandleFunc("POST /api/respond", s.handleStamp(desk.KindRespond))
	s.mux.HandleFunc("POST /api/resolve", s.handleStamp(desk.KindResolve))
	s.mux.HandleFunc("POST /api/csat", s.handleScore)
	s.mux.HandleFunc("POST /api/correct", s.handleCorrect)
	s.mux.HandleFunc("POST /api/void", s.handleVoid)
	s.mux.HandleFunc("POST /api/notice", s.handleNotice)
	s.mux.HandleFunc("POST /api/notice-sent", s.handleNoticeSent)
}

// ---------- reads ----------

type contractInfo struct {
	desk.Contract
	ZoneLabel string `json:"zoneLabel"`
}

type ticketRef struct {
	ID     string `json:"id"`
	Client string `json:"client"`
	Site   string `json:"site"`
	State  string `json:"state"`
}

type stateResponse struct {
	Now        time.Time       `json:"now"`
	DataFile   string          `json:"dataFile"`
	Entries    int             `json:"entries"`
	HeadSeq    int             `json:"headSeq"`
	Head       string          `json:"head"`
	Broken     *desk.Break     `json:"broken"`
	Channels   []string        `json:"channels"`
	Contracts  []contractInfo  `json:"contracts"`
	Engineers  []desk.Engineer `json:"engineers"`
	Zones      []string        `json:"zones"`
	Tickets    []ticketRef     `json:"tickets"`
	LateLogMin int             `json:"lateLogMinutes"`
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	out := stateResponse{Now: s.now().UTC(), DataFile: s.store.Path(), Channels: desk.Channels, LateLogMin: desk.LateLogMinutes,
		Contracts: []contractInfo{}, Zones: []string{}, Tickets: []ticketRef{}}
	s.store.Read(func(d *desk.Desk) {
		out.Entries = len(d.Entries)
		out.HeadSeq, out.Head = d.Head()
		out.Broken = d.Broken
		for _, c := range d.Contracts() {
			out.Contracts = append(out.Contracts, contractInfo{Contract: c, ZoneLabel: c.Calendar.Zone.Label()})
		}
		out.Engineers = d.Engineers()
		seen := map[string]bool{}
		for _, g := range out.Engineers {
			for _, z := range g.Zones {
				if !seen[desk.Key(z)] {
					seen[desk.Key(z)] = true
					out.Zones = append(out.Zones, z)
				}
			}
		}
		for _, t := range d.Tickets() {
			state := "open"
			switch {
			case t.Voided != nil:
				state = "void"
			case t.Resolved != nil:
				state = "resolved"
			}
			out.Tickets = append(out.Tickets, ticketRef{ID: t.ID, Client: t.Open.Contract.Client, Site: t.Open.Site, State: state})
		}
	})
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleBoard(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	var out []desk.View
	s.store.Read(func(d *desk.Desk) { out = d.Board(now) })
	writeJSON(w, http.StatusOK, map[string]any{"asOf": now.UTC(), "rows": out})
}

type timelineRow struct {
	Seq      int       `json:"seq"`
	Kind     string    `json:"kind"`
	Recorded time.Time `json:"recorded"`
	Hash     string    `json:"hash"`
	Text     string    `json:"text"`
}

type noticeOut struct {
	desk.NoticeState
	Link string `json:"link"`
}

type ticketResponse struct {
	desk.View
	Timeline []timelineRow  `json:"timeline"`
	Links    []noticeOut    `json:"links"`
	Holders  map[string]int `json:"holders"`
}

func (s *Server) handleTicket(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	now := s.now()
	var out ticketResponse
	found := false
	s.store.Read(func(d *desk.Desk) {
		t, ok := d.Ticket(id)
		if !ok {
			return
		}
		found = true
		out.View = d.View(t, now)
		z := t.Open.Contract.Calendar.Zone
		out.Holders = map[string]int{}
		for _, f := range []string{"received", "responded", "resolved", "priority"} {
			if h := t.Holder(f); h > 0 {
				out.Holders[f] = h
			}
		}
		noticeTicket := map[string]bool{}
		for _, n := range t.Notices {
			noticeTicket[n] = true
		}
		for _, e := range d.Entries {
			if e.Ticket == id || (e.Kind == desk.KindNoticeSent && noticeTicket[e.NoticeSent]) {
				out.Timeline = append(out.Timeline, timelineRow{Seq: e.Seq, Kind: e.Kind, Recorded: e.Recorded, Hash: e.Hash, Text: describe(e, z)})
			}
		}
		for _, n := range d.TicketNotices(t) {
			out.Links = append(out.Links, noticeOut{NoticeState: n, Link: desk.WaLink(n.Phone, n.Text)})
		}
	})
	if !found {
		writeError(w, http.StatusNotFound, fmt.Errorf("there is no ticket %q", id))
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// describe is one line of a ticket's history in words.
func describe(e desk.Entry, z desk.Zone) string {
	switch e.Kind {
	case desk.KindOpen:
		o := e.Open
		return fmt.Sprintf("Opened: P%d by %s, complaint received %s, under contract %s version %d", o.Priority, o.Channel, desk.Local(o.Received, z), o.Contract.ID, o.Contract.Version)
	case desk.KindAssign:
		return fmt.Sprintf("Assigned to %s (%s)", e.Assign.Name, e.Assign.Reason)
	case desk.KindRespond:
		return fmt.Sprintf("Response at %s. %s", desk.Local(e.Stamp.At, z), e.Stamp.Note)
	case desk.KindResolve:
		return fmt.Sprintf("Resolved at %s. Fix: %s", desk.Local(e.Stamp.At, z), e.Stamp.Note)
	case desk.KindCSAT:
		return fmt.Sprintf("Satisfaction score %d of 5 (%s). %s", e.Score.Score, e.Score.Source, e.Score.Comment)
	case desk.KindCorrect:
		c := e.Correct
		to := fmt.Sprintf("P%d", c.Priority)
		if c.At != nil {
			to = desk.Local(*c.At, z)
		}
		return fmt.Sprintf("CORRECTION of %s, superseding entry %d: now %s. Reason: %s", c.Field, c.Supersedes, to, c.Reason)
	case desk.KindVoid:
		return "VOIDED: " + e.Void.Reason
	case desk.KindNotice:
		return fmt.Sprintf("Message %s (%s) prepared for %s; not sent by this tool", e.Notice.ID, e.Notice.Purpose, e.Notice.To)
	case desk.KindNoticeSent:
		return fmt.Sprintf("Message %s marked sent by the desk", e.NoticeSent)
	}
	return e.Kind
}

func (s *Server) report(r *http.Request) (desk.Report, error) {
	q := r.URL.Query()
	var out desk.Report
	var err error
	s.store.Read(func(d *desk.Desk) { out, err = d.BuildReport(q.Get("contract"), q.Get("from"), q.Get("to"), s.now()) })
	return out, err
}

func (s *Server) handleReport(w http.ResponseWriter, r *http.Request) {
	out, err := s.report(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleReportCSV(w http.ResponseWriter, r *http.Request) {
	out, err := s.report(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="sla-report-%s-to-%s.csv"`, out.From, out.To))
	_ = out.WriteCSV(w)
}

func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	var out map[string]any
	s.store.Read(func(d *desk.Desk) {
		seq, head := d.Head()
		out = map[string]any{"ok": desk.Verify(d.Entries) == nil, "entries": len(d.Entries), "break": desk.Verify(d.Entries), "headSeq": seq, "head": head}
	})
	writeJSON(w, http.StatusOK, out)
}

// ---------- writes ----------

type dayInput struct {
	Open  string `json:"open"`
	Close string `json:"close"`
}

type termsInput struct {
	Response   string `json:"response"`
	Resolution string `json:"resolution"`
}

type contractInput struct {
	ID        string        `json:"id"`
	Client    string        `json:"client"`
	Reference string        `json:"reference"`
	Zone      string        `json:"zone"`
	Always    bool          `json:"always"`
	Week      [7]dayInput   `json:"week"`
	Holidays  string        `json:"holidays"`
	Terms     [4]termsInput `json:"terms"`
	AtRiskPct int           `json:"atRiskPct"`
	Level1    desk.Contact  `json:"level1"`
	Level2    desk.Contact  `json:"level2"`
}

func (in contractInput) contract() (desk.Contract, error) {
	c := desk.Contract{ID: in.ID, Client: in.Client, Reference: strings.TrimSpace(in.Reference), AtRiskPct: in.AtRiskPct,
		Level1: in.Level1, Level2: in.Level2, Calendar: desk.Calendar{Zone: desk.Zone(in.Zone), Always: in.Always}}
	if !in.Always {
		for day, w := range in.Week {
			if strings.TrimSpace(w.Open) == "" && strings.TrimSpace(w.Close) == "" {
				continue
			}
			o, err := desk.ParseClock(w.Open)
			if err != nil {
				return c, fmt.Errorf("%s opening: %w", time.Weekday(day), err)
			}
			cl, err := desk.ParseClock(w.Close)
			if err != nil {
				return c, fmt.Errorf("%s closing: %w", time.Weekday(day), err)
			}
			if o == cl {
				return c, fmt.Errorf("%s: opening and closing are both %s; leave both blank for a closed day", time.Weekday(day), w.Open)
			}
			c.Calendar.Week[day] = desk.Window{Open: o, Close: cl}
		}
		for _, h := range strings.FieldsFunc(in.Holidays, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' || r == '\t' || r == '\r' }) {
			c.Calendar.Holidays = append(c.Calendar.Holidays, h)
		}
	}
	for i, t := range in.Terms {
		resp, err := desk.ParseDuration(t.Response)
		if err != nil {
			return c, fmt.Errorf("P%d response: %w", i+1, err)
		}
		res, err := desk.ParseDuration(t.Resolution)
		if err != nil {
			return c, fmt.Errorf("P%d resolution: %w", i+1, err)
		}
		c.Terms[i] = desk.Terms{Response: resp, Resolution: res}
	}
	return c, nil
}

func (s *Server) handleContract(w http.ResponseWriter, r *http.Request) {
	var in contractInput
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	c, err := in.contract()
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var older []string
	var saved desk.Entry
	if err := s.store.Write(func(d *desk.Desk) error {
		var err error
		saved, older, err = d.PutContract(c, s.now())
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"contract": saved.Contract, "olderOpen": older})
}

type engineerInput struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Phone  string `json:"phone"`
	Zones  string `json:"zones"`
	Active bool   `json:"active"`
}

func (s *Server) handleEngineer(w http.ResponseWriter, r *http.Request) {
	var in engineerInput
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	g := desk.Engineer{ID: in.ID, Name: in.Name, Phone: in.Phone, Active: in.Active, Zones: strings.Split(in.Zones, ",")}
	var saved desk.Entry
	if err := s.store.Write(func(d *desk.Desk) error {
		var err error
		saved, err = d.PutEngineer(g, s.now())
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, saved.Engineer)
}

type openInput struct {
	desk.OpenRequest
	Received string `json:"received"`
}

func (s *Server) handleOpen(w http.ResponseWriter, r *http.Request) {
	var in openInput
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var id, warning string
	if err := s.store.Write(func(d *desk.Desk) error {
		req := in.OpenRequest
		c := d.LatestContract(req.Contract)
		if c.ID == "" {
			return errors.New("pick the client's contract")
		}
		received, err := desk.ParseLocal(in.Received, c.Calendar.Zone)
		if err != nil {
			return fmt.Errorf("complaint received: %w", err)
		}
		req.Received = received
		t, warn, err := d.OpenTicket(req, s.now())
		if t != nil {
			id = t.ID
		}
		warning = warn
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id, "warning": warning})
}

type assignInput struct {
	Ticket   string `json:"ticket"`
	Engineer string `json:"engineer"`
	Auto     bool   `json:"auto"`
	Reason   string `json:"reason"`
}

func (s *Server) handleAssign(w http.ResponseWriter, r *http.Request) {
	var in assignInput
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.write(w, func(d *desk.Desk) error {
		var err error
		if in.Auto {
			_, err = d.AutoAssign(in.Ticket, s.now())
		} else {
			_, err = d.Assign(in.Ticket, in.Engineer, in.Reason, s.now())
		}
		return err
	})
}

type stampInput struct {
	Ticket string `json:"ticket"`
	At     string `json:"at"`
	Note   string `json:"note"`
}

func (s *Server) handleStamp(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in stampInput
		if err := decodeBody(r, &in); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		s.write(w, func(d *desk.Desk) error {
			at, err := ticketTime(d, in.Ticket, in.At)
			if err != nil {
				return err
			}
			if kind == desk.KindRespond {
				_, err = d.Respond(in.Ticket, at, in.Note, s.now())
			} else {
				_, err = d.Resolve(in.Ticket, at, in.Note, s.now())
			}
			return err
		})
	}
}

// ticketTime reads a time typed for a ticket in that ticket's contract zone.
func ticketTime(d *desk.Desk, ticket, raw string) (time.Time, error) {
	t, ok := d.Ticket(ticket)
	if !ok {
		return time.Time{}, fmt.Errorf("there is no ticket %q", ticket)
	}
	return desk.ParseLocal(raw, t.Open.Contract.Calendar.Zone)
}

type scoreInput struct {
	Ticket string `json:"ticket"`
	desk.Score
}

func (s *Server) handleScore(w http.ResponseWriter, r *http.Request) {
	var in scoreInput
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.write(w, func(d *desk.Desk) error { _, err := d.RecordScore(in.Ticket, in.Score, s.now()); return err })
}

type correctInput struct {
	Ticket   string `json:"ticket"`
	Field    string `json:"field"`
	At       string `json:"at"`
	Priority int    `json:"priority"`
	Reason   string `json:"reason"`
}

func (s *Server) handleCorrect(w http.ResponseWriter, r *http.Request) {
	var in correctInput
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.write(w, func(d *desk.Desk) error {
		var at time.Time
		switch in.Field {
		case "priority":
		case "received", "responded", "resolved":
			var err error
			if at, err = ticketTime(d, in.Ticket, in.At); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%q cannot be corrected; only received, responded, resolved and priority can", in.Field)
		}
		_, err := d.Correct(in.Ticket, in.Field, at, in.Priority, in.Reason, s.now())
		return err
	})
}

type voidInput struct {
	Ticket string `json:"ticket"`
	Reason string `json:"reason"`
}

func (s *Server) handleVoid(w http.ResponseWriter, r *http.Request) {
	var in voidInput
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.write(w, func(d *desk.Desk) error { _, err := d.VoidTicket(in.Ticket, in.Reason, s.now()); return err })
}

type noticeInput struct {
	Ticket  string `json:"ticket"`
	Purpose string `json:"purpose"`
	Notice  string `json:"notice"`
}

func (s *Server) handleNotice(w http.ResponseWriter, r *http.Request) {
	var in noticeInput
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var out noticeOut
	if err := s.store.Write(func(d *desk.Desk) error {
		n, err := d.PrepareNotice(in.Ticket, in.Purpose, s.now())
		out = noticeOut{NoticeState: n, Link: desk.WaLink(n.Phone, n.Text)}
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleNoticeSent(w http.ResponseWriter, r *http.Request) {
	var in noticeInput
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.write(w, func(d *desk.Desk) error { _, err := d.MarkSent(in.Notice, s.now()); return err })
}

// write runs one change and answers ok or the reason it was refused.
func (s *Server) write(w http.ResponseWriter, fn func(d *desk.Desk) error) {
	if err := s.store.Write(fn); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---------- plumbing ----------

func decodeBody(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("could not read the request: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(true)
	_ = encoder.Encode(payload)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
