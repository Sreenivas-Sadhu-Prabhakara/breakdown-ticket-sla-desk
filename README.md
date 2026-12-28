# Breakdown Ticket & SLA Desk

Part of [Open MSME](https://sreenivas-sadhu-prabhakara.github.io/openmsme/) — open-source tools for micro and small businesses in India and the Philippines.

## What it does

Breakdown complaints arrive on WhatsApp, calls, missed calls and SMS, get lost, and at renewal time the client disputes whether the contracted response or resolution time was met. This desk:

- turns each complaint into a ticket, opened with **the time the complaint arrived** (the WhatsApp timestamp, the call-log entry) — kept separate from the time it was typed in, with a gap over 30 minutes flagged on the ticket and in the report;
- runs a **response clock and a resolution clock** per ticket from the client's contract: per-priority (P1–P4) commitments in covered hours (one window per weekday, a holiday list) or 24x7, in IST (UTC+05:30) or PHT (UTC+08:00). The whole contract is **copied into the ticket** when it opens, so a later contract change cannot rewrite what an old ticket was promised; saving a change names the tickets still open under the old version;
- **auto-assigns** to the active engineer covering the ticket's zone with the fewest open tickets (zones match with case, spaces and punctuation ignored). If nobody covers the zone the ticket still opens, unassigned, and says so;
- shows an **escalation due** at the contract's at-risk point (level 1) and at breach (level 2), and prepares the message to the contract's named contact with a `wa.me` link. **It sends nothing.** A message reads "prepared, NOT marked sent" until the desk marks it sent;
- records the **response, the fix, and the client's 1–5 satisfaction score** (with how it was obtained);
- reports **SLA adherence per client** for a period, overall and per priority, with CSV export and a print layout.

Everything is one append-only log. Nothing is edited or deleted: a wrong time or priority is fixed by a **correction entry** that names the entry it supersedes and carries a reason; the ticket shows both. Each entry carries a SHA-256 hash of its content and the previous entry's hash (canonical form tagged `sla-desk-entry-v1`); **Data & integrity → Check** re-walks the chain and names where it breaks. A file whose chain is broken opens read-only with the break shown on every page.

## Who it's for

AMC and facility-service firms — lifts, DG sets, HVAC, pumps, fire systems, IT — handling reactive breakdown calls from clients under service contracts, in India and the Philippines.

## The rules it implements

There is no statute here: the rules are **your own contract's terms**, which you type in. The tool's own conventions are stated in the interface where they apply.

| Rule | Where it comes from | Checked |
|---|---|---|
| Response / resolution times per priority, covered hours, holidays, at-risk %, escalation contacts | The client's signed contract, typed in by you. The tool ships no default terms. | — |
| When a clock is "met": the response or fix is recorded at or before the due time; the due time is the first moment the covered time since arrival reaches the commitment. A due time on closing time stays there (so a response that evening is late). | This tool's rule, printed on the Open tickets tab. Check it against your contract's wording. | — |
| A complaint outside covered hours starts its clock at the next opening | Usual reading of "business hours" SLAs; this tool's rule | — |
| Adherence % = met ÷ (met + breached), rounded **down** to 0.1; open-past-due counts as breached; pending, no-SLA and void are left out and shown | This tool's rule, printed under the report | — |
| At-risk point 75% (starting value only, editable per contract); "typed in late" = more than 30 min after arrival | This tool's conventions, not from any rule | — |
| IST = UTC+05:30, PHT = UTC+08:00, no daylight saving | IANA time zone database, zones Asia/Kolkata and Asia/Manila — https://www.iana.org/time-zones | not re-checked online for this release |
| Click-to-chat link `https://wa.me/<number in full international format, digits only>?text=<URL-encoded text>`; the message is only pre-filled, the person must press send | WhatsApp Help Center, "How to use click to chat" — https://faq.whatsapp.com/5913398998672934/ | 29 Dec 2026 |

## Install and run

Needs Go 1.25 or newer to build. Standard library only.

```sh
go build .
./breakdown-ticket-sla-desk -addr 127.0.0.1:8080 -data ./breakdown-ticket-sla-desk-data.json
```

Open the printed address in a browser on the same machine. Set up a contract, then engineers, then log complaints. Tests: `gofmt -l . && go vet ./... && go test ./...`.

**Your data.** Everything is in the one `-data` file (mode 0600: readable by your own computer account and by administrators of that computer, nobody else). It holds reporters' names and phone numbers and engineers' phone numbers. Back it up by copying it; restore by stopping the tool and putting the copy back. An empty, cut-off, foreign or unreplayable file is refused at start-up rather than opened as an empty desk. The CSV report leaves out reporters' phone numbers and has no names in its filename.

## Scope and accuracy — what it does NOT do

- It does **not** receive WhatsApp, calls, missed calls or SMS. No telephony, no WhatsApp Business API, no web form exposed to clients: the desk types each complaint in.
- It **sends nothing** and makes no network call. Every message is sent, or not, by a person.
- **No clock pause** ("stop the clock while awaiting the client") — if your contract allows it, figures here read worse than under the contract. **No re-open** of a resolved ticket (open a new one); a recorded resolution can be corrected but not removed. **One covered window per day** (no split shifts).
- One desk on one computer: it does not sync between machines.
- The hash chain detects edits to the file after they were written. It **cannot** stop the owner of the file from writing a whole new chain. To make it useful in a dispute, give the client the last entry number and hash printed on each report.
- The report is this tool's own working layout, not any prescribed or contractual format, and the tool does not make anyone compliant with a contract.
- Times are judged to the minute as typed. The tool cannot know whether a typed time is true; the typing-in time and corrections are what it can show.

MIT licence.
