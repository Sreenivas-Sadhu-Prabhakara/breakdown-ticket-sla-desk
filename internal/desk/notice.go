package desk

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Purposes of a prepared message.
var Purposes = []string{"ack", "assign", "escalate-1", "escalate-2", "csat"}

// WaLink is a WhatsApp click-to-chat link that opens the message ready to
// send on the desk's own phone or WhatsApp Web. The tool itself sends nothing.
func WaLink(phone, text string) string {
	return "https://wa.me/" + phone + "?text=" + strings.ReplaceAll(url.QueryEscape(text), "+", "%20")
}

// Local writes a time in the contract's zone, with the zone named.
func Local(t time.Time, z Zone) string {
	loc, err := z.Location()
	if err != nil {
		return t.UTC().Format("02 Jan 2006 15:04 UTC")
	}
	return t.In(loc).Format("02 Jan 2006 15:04 ") + loc.String()
}

func due(k Clock, z Zone) string {
	if k.Deadline == nil {
		return "no commitment"
	}
	return Local(*k.Deadline, z)
}

// PrepareNotice composes a message for a ticket and records that it was
// prepared. It is never shown as sent until the desk marks it sent.
func (d *Desk) PrepareNotice(ticket, purpose string, now time.Time) (NoticeState, error) {
	t, ok := d.tickets[ticket]
	if !ok {
		return NoticeState{}, fmt.Errorf("there is no ticket %q", ticket)
	}
	if !contains(Purposes, purpose) {
		return NoticeState{}, fmt.Errorf("unknown kind of message %q", purpose)
	}
	v := d.View(t, now)
	c := t.Open.Contract
	z := c.Calendar.Zone
	head := fmt.Sprintf("Ticket %s · %s · %s · P%d", t.ID, c.Client, t.Open.Site, t.Priority)
	var to, phone, text string
	switch purpose {
	case "ack":
		to, phone = t.Open.Reporter, t.Open.Phone
		text = fmt.Sprintf("We have logged your breakdown complaint.\n%s\nProblem: %s\nReceived: %s\nResponse due by: %s\nResolution due by: %s\nPlease quote %s in any follow-up.",
			head, t.Open.Problem, Local(t.Received, z), due(v.Response, z), due(v.Resolution, z), t.ID)
	case "assign":
		cur := t.Current()
		if cur == nil {
			return NoticeState{}, errors.New("assign the ticket first")
		}
		g := d.engineers[cur.Engineer]
		to, phone = g.Name, g.Phone
		contact := strings.TrimSpace(t.Open.Reporter + " " + t.Open.Phone)
		text = fmt.Sprintf("New breakdown assigned to you.\n%s\nZone: %s\nAsset: %s\nProblem: %s\nContact: %s\nResponse due by: %s\nResolution due by: %s",
			head, t.Open.Zone, t.Open.Asset, t.Open.Problem, contact, due(v.Response, z), due(v.Resolution, z))
	case "escalate-1", "escalate-2":
		level := 1
		who := c.Level1
		if purpose == "escalate-2" {
			level, who = 2, c.Level2
		}
		if v.Escalation < level {
			return NoticeState{}, fmt.Errorf("ticket %s is not due for a level %d escalation now", t.ID, level)
		}
		to, phone = who.Name, who.Phone
		assigned := "nobody"
		if cur := t.Current(); cur != nil {
			assigned = cur.Name
		}
		var lines []string
		for _, k := range []struct {
			name string
			c    Clock
		}{{"Response", v.Response}, {"Resolution", v.Resolution}} {
			if k.c.Stopped != nil || k.c.Deadline == nil {
				continue
			}
			switch k.c.State {
			case StateBreached:
				lines = append(lines, fmt.Sprintf("%s SLA BREACHED: was due by %s, late by %s.", k.name, due(k.c, z), HHMM(k.c.LateBy)))
			case StateAtRisk:
				lines = append(lines, fmt.Sprintf("%s SLA at risk: %s of %s covered time used, due by %s.", k.name, HHMM(k.c.UsedMin), HHMM(k.c.Committed), due(k.c, z)))
			}
		}
		text = fmt.Sprintf("Escalation level %d.\n%s\nProblem: %s\nAssigned to: %s\n%s", level, head, t.Open.Problem, assigned, strings.Join(lines, "\n"))
	case "csat":
		if t.Resolved == nil {
			return NoticeState{}, errors.New("resolve the ticket before asking for a score")
		}
		to, phone = t.Open.Reporter, t.Open.Phone
		text = fmt.Sprintf("Your breakdown ticket %s at %s was resolved on %s.\nHow satisfied are you with the service, from 1 (very unhappy) to 5 (very happy)? Please reply with one number.",
			t.ID, t.Open.Site, Local(*t.Resolved, z))
	}
	if phone == "" {
		return NoticeState{}, fmt.Errorf("there is no phone number for %q; add one before preparing this message", strings.TrimSpace(to+" ("+purpose+")"))
	}
	n := Notice{ID: fmt.Sprintf("N-%04d", len(d.noticeOrder)+1), Purpose: purpose, To: to, Phone: phone, Text: text}
	if _, err := d.commit(Entry{Kind: KindNotice, Ticket: ticket, Notice: &n}, now); err != nil {
		return NoticeState{}, err
	}
	return *d.notices[n.ID], nil
}
