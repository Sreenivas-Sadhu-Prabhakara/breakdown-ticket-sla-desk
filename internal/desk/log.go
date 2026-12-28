package desk

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// EntryVersion tags the canonical form an entry is hashed under. A later
// release that adds a field gives new entries a new tag and keeps hashing the
// old ones under this one, so an old chain does not read as broken.
const EntryVersion = "sla-desk-entry-v1"

// Kinds of entry. Everything the desk knows is one of these, appended in
// order; nothing is ever edited or deleted.
const (
	KindContract   = "contract"    // a client contract, or a new version of one
	KindEngineer   = "engineer"    // an engineer, or a change to one
	KindOpen       = "open"        // a ticket is opened, with the contract terms copied in
	KindAssign     = "assign"      // a ticket is given to an engineer
	KindRespond    = "respond"     // the contracted response happened
	KindResolve    = "resolve"     // the breakdown was fixed
	KindCSAT       = "csat"        // the client's satisfaction score
	KindCorrect    = "correct"     // a recorded time or the priority was wrong; the original stays
	KindVoid       = "void"        // the ticket was a duplicate or opened in error
	KindNotice     = "notice"      // a message was prepared for someone to send by hand
	KindNoticeSent = "notice-sent" // the desk says it sent that message
)

// Contact is a person to escalate to.
type Contact struct {
	Name  string `json:"name"`
	Phone string `json:"phone"`
}

// Terms is one priority's commitment, in covered minutes. Zero means the
// contract makes no commitment of that kind for that priority.
type Terms struct {
	Response   int `json:"response"`
	Resolution int `json:"resolution"`
}

// Contract is a client's service contract at one version.
type Contract struct {
	ID        string   `json:"id"`
	Version   int      `json:"version"`
	Client    string   `json:"client"`
	Reference string   `json:"reference,omitempty"` // the contract's own number or clause, in the owner's words
	Calendar  Calendar `json:"calendar"`
	Terms     [4]Terms `json:"terms"`     // P1 .. P4
	AtRiskPct int      `json:"atRiskPct"` // first escalation once this share of an SLA is used
	Level1    Contact  `json:"level1"`    // told when a clock is at risk
	Level2    Contact  `json:"level2"`    // told when a clock is breached
}

// Engineer is a field engineer who can be assigned tickets.
type Engineer struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Phone  string   `json:"phone,omitempty"`
	Zones  []string `json:"zones"`
	Active bool     `json:"active"`
}

// Opening is everything known when a ticket is opened. The contract is
// copied in whole, so a later change to the contract cannot change what this
// ticket was promised.
type Opening struct {
	Contract Contract  `json:"contract"`
	Priority int       `json:"priority"` // 1 .. 4
	Channel  string    `json:"channel"`
	Received time.Time `json:"received"` // when the complaint reached the firm, as the desk states it
	Site     string    `json:"site"`
	Zone     string    `json:"zone"`
	Asset    string    `json:"asset,omitempty"`
	Problem  string    `json:"problem"`
	Reporter string    `json:"reporter,omitempty"`
	Phone    string    `json:"phone,omitempty"`
}

// Assignment gives a ticket to an engineer.
type Assignment struct {
	Engineer string `json:"engineer"`
	Name     string `json:"name"`
	Auto     bool   `json:"auto"`
	Reason   string `json:"reason"`
}

// Stamp is a response or a resolution: when it happened, as the desk states
// it, and what was done.
type Stamp struct {
	At   time.Time `json:"at"`
	Note string    `json:"note"`
}

// Score is a customer-satisfaction answer, 1 (very unhappy) to 5 (very happy).
type Score struct {
	Score   int    `json:"score"`
	Comment string `json:"comment,omitempty"`
	Source  string `json:"source"` // how the answer was obtained
}

// Correction replaces one recorded value. The entry it supersedes stays in
// the log and stays visible.
type Correction struct {
	Field      string     `json:"field"` // received, responded, resolved or priority
	At         *time.Time `json:"at,omitempty"`
	Priority   int        `json:"priority,omitempty"`
	Supersedes int        `json:"supersedes"` // seq of the entry that held the old value
	Reason     string     `json:"reason"`
}

// Void takes a ticket out of the report, with the reason kept.
type Void struct {
	Reason string `json:"reason"`
}

// Notice is a message the tool prepared. The tool never sends it.
type Notice struct {
	ID      string `json:"id"`
	Purpose string `json:"purpose"` // ack, assign, escalate-1, escalate-2, csat
	To      string `json:"to"`
	Phone   string `json:"phone"`
	Text    string `json:"text"`
}

// Entry is one line of the log.
type Entry struct {
	V          string      `json:"v"`
	Seq        int         `json:"seq"`
	Kind       string      `json:"kind"`
	Recorded   time.Time   `json:"recorded"` // the tool's own clock when the entry was written
	Ticket     string      `json:"ticket,omitempty"`
	Contract   *Contract   `json:"contract,omitempty"`
	Engineer   *Engineer   `json:"engineer,omitempty"`
	Open       *Opening    `json:"open,omitempty"`
	Assign     *Assignment `json:"assign,omitempty"`
	Stamp      *Stamp      `json:"stamp,omitempty"`
	Score      *Score      `json:"score,omitempty"`
	Correct    *Correction `json:"correct,omitempty"`
	Void       *Void       `json:"void,omitempty"`
	Notice     *Notice     `json:"notice,omitempty"`
	NoticeSent string      `json:"noticeSent,omitempty"`
	Prev       string      `json:"prev"`
	Hash       string      `json:"hash"`
}

// ComputeHash is the entry's hash: SHA-256 over the previous hash and the
// entry's own canonical JSON with the hash field left empty.
func ComputeHash(e Entry) (string, error) {
	if e.V != EntryVersion {
		return "", fmt.Errorf("entry %d has version %q, which this release cannot verify", e.Seq, e.V)
	}
	e.Hash = ""
	raw, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	sum.Write([]byte(e.Prev))
	sum.Write([]byte{'\n'})
	sum.Write(raw)
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// Break says where a chain stops verifying.
type Break struct {
	Index  int    `json:"index"` // position in the file, from 0
	Seq    int    `json:"seq"`
	Reason string `json:"reason"`
}

// Verify re-walks the chain from the first entry and returns the first place
// it breaks, or nil when every entry hashes to what it says and links to the
// one before it.
func Verify(entries []Entry) *Break {
	prev := ""
	for i, e := range entries {
		if e.Seq != i+1 {
			return &Break{Index: i, Seq: e.Seq, Reason: fmt.Sprintf("entry at position %d says it is number %d", i+1, e.Seq)}
		}
		if e.Prev != prev {
			return &Break{Index: i, Seq: e.Seq, Reason: "it does not link to the entry before it"}
		}
		h, err := ComputeHash(e)
		if err != nil {
			return &Break{Index: i, Seq: e.Seq, Reason: err.Error()}
		}
		if h != e.Hash {
			return &Break{Index: i, Seq: e.Seq, Reason: "its content no longer matches its hash: it was changed after it was written"}
		}
		prev = e.Hash
	}
	return nil
}
