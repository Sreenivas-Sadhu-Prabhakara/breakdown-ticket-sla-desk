/* Breakdown Ticket & SLA Desk — interface. Talks only to /api on this same
   address. Every piece of text is set with textContent, never innerHTML. */
(function () {
  "use strict";

  var OFFSET = { IN: 330, PH: 480 }, ZNAME = { IN: "IST", PH: "PHT" };
  var DAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
  var DAY_ORDER = [1, 2, 3, 4, 5, 6, 0];
  var STATE_LABEL = { met: "Met", breached: "Breached", "at-risk": "At risk", running: "Running", none: "No SLA", void: "Void" };
  var PURPOSE_LABEL = { ack: "Acknowledgement to reporter", assign: "Brief for engineer", "escalate-1": "Escalation level 1",
    "escalate-2": "Escalation level 2", csat: "Satisfaction question" };
  var S = null;          // last /api/state
  var current = null;    // ticket shown on the Ticket tab
  var boardTimer = null;

  function $(id) { return document.getElementById(id); }
  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = String(text);
    return n;
  }
  function add(parent) { for (var i = 1; i < arguments.length; i++) if (arguments[i]) parent.appendChild(arguments[i]); return parent; }
  function clear(n) { while (n.firstChild) n.removeChild(n.firstChild); return n; }
  function opt(value, label) { var o = document.createElement("option"); o.value = value; o.textContent = label; return o; }

  function api(method, path, body) {
    var init = { method: method, headers: {} };
    if (body !== undefined) { init.headers["Content-Type"] = "application/json"; init.body = JSON.stringify(body); }
    return fetch(path, init).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (j) {
        if (!r.ok) throw new Error(j.error || ("The tool answered " + r.status));
        return j;
      });
    });
  }

  function flash(msg, level) {
    var f = $("flash");
    f.textContent = msg; f.dataset.level = level || "ok"; f.hidden = false;
    f.scrollIntoView({ block: "nearest" });
  }
  function fail(e) { flash(e.message || String(e), "bad"); }

  // ---- time, always in the ticket's or contract's own zone ----
  function shifted(ms, zone) { return new Date(ms + (OFFSET[zone] || 0) * 60000); }
  function fmt(iso, zone) {
    if (!iso) return "—";
    var d = shifted(Date.parse(iso), zone);
    var mon = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"][d.getUTCMonth()];
    return pad(d.getUTCDate()) + " " + mon + " " + d.getUTCFullYear() + " " + pad(d.getUTCHours()) + ":" + pad(d.getUTCMinutes()) + " " + (ZNAME[zone] || "UTC");
  }
  function pad(n) { return (n < 10 ? "0" : "") + n; }
  function nowLocal(zone) { return shifted(Date.now(), zone).toISOString().slice(0, 16); } // taken at the click, never at page load
  function hm(min) { min = Math.max(0, min | 0); return Math.floor(min / 60) + ":" + pad(min % 60); }
  function todayISO() { var d = new Date(); return d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate()); }

  function contractById(id) { return (S.contracts || []).filter(function (c) { return c.id === id; })[0]; }

  function termsText(c, p) {
    if (!c) return "";
    var t = c.terms[p - 1];
    var cal = c.calendar.always ? "24x7" : "covered hours only";
    return "P" + p + " under " + c.client + " (version " + c.version + "): response " + (t.response ? hm(t.response) : "no commitment") +
      ", resolution " + (t.resolution ? hm(t.resolution) : "no commitment") + " — " + cal + ", " + c.zoneLabel + ".";
  }

  function clockLine(k, zone) {
    if (k.error) return "Cannot be worked out: " + k.error;
    switch (k.state) {
      case "none": return "No commitment for this priority.";
      case "void": return "Ticket void.";
      case "met": return "Due " + fmt(k.deadline, zone) + ". Done " + fmt(k.stopped, zone) + " after " + hm(k.usedMin) + " of covered time.";
      case "breached":
        if (k.stopped) return "Due " + fmt(k.deadline, zone) + ". Done " + fmt(k.stopped, zone) + ", late by " + hm(k.lateBy) + " (wall clock).";
        return "Was due " + fmt(k.deadline, zone) + ". Not done; late by " + hm(k.lateBy) + " and counting.";
      default: return "Due " + fmt(k.deadline, zone) + ". " + hm(k.leftMin) + " of covered time left; " + hm(k.usedMin) + " of " + hm(k.committed) + " used.";
    }
  }
  function chip(state, prefix) { return el("span", "chip " + state, (prefix ? prefix + ": " : "") + (STATE_LABEL[state] || state)); }

  // ---- tabs ----
  var tabs = document.querySelectorAll("[data-tab]");
  function show(name) {
    for (var i = 0; i < tabs.length; i++) {
      var t = tabs[i].dataset.tab;
      tabs[i].setAttribute("aria-pressed", t === name ? "true" : "false");
      $("panel-" + t).hidden = t !== name;
    }
    $("flash").hidden = true;
    if (boardTimer) { clearInterval(boardTimer); boardTimer = null; }
    if (name === "board") { loadBoard(); boardTimer = setInterval(loadBoard, 60000); }
    if (name === "ticket" && current) loadTicket(current);
    if (name === "report") { if (!$("report-from").value) $("report-from").value = todayISO().slice(0, 8) + "01"; if (!$("report-to").value) $("report-to").value = todayISO(); }
    if (name === "data") renderData();
  }
  for (var i = 0; i < tabs.length; i++) tabs[i].addEventListener("click", function (e) { show(e.currentTarget.dataset.tab); });

  // ---- state ----
  function loadState() {
    return api("GET", "/api/state").then(function (s) {
      S = s;
      $("data-file").textContent = s.dataFile;
      var b = $("broken");
      if (s.broken) {
        b.textContent = "Integrity check FAILED at entry " + s.broken.seq + ": " + s.broken.reason + ". The log is read-only until the data file is restored from a good copy. Figures below may not be what was recorded.";
        b.hidden = false;
      } else b.hidden = true;
      fillSelects();
      renderContracts();
      renderEngineers();
    });
  }

  function fillSelects() {
    var keepC = $("new-contract").value, keepR = $("report-contract").value, keepT = $("ticket-pick").value;
    var nc = clear($("new-contract")), rc = clear($("report-contract"));
    add(nc, opt("", "— choose the client —"));
    add(rc, opt("", "Every client"));
    S.contracts.forEach(function (c) { add(nc, opt(c.id, c.client + " (" + c.id + ")")); add(rc, opt(c.id, c.client + " (" + c.id + ")")); });
    nc.value = contractById(keepC) ? keepC : (S.contracts.length === 1 ? S.contracts[0].id : "");
    rc.value = contractById(keepR) ? keepR : "";
    $("new-nocontract").hidden = S.contracts.length > 0;

    var na = clear($("new-assign"));
    add(na, opt("auto", "Pick by zone (fewest open tickets)"), opt("none", "Leave unassigned"));
    var ae = clear($("assign-engineer"));
    add(ae, opt("", "— choose an engineer —"));
    S.engineers.forEach(function (g) {
      if (!g.active) return;
      add(na, opt("e:" + g.id, g.name + " (" + g.zones.join(", ") + ")"));
      add(ae, opt(g.id, g.name + " (" + g.zones.join(", ") + ")"));
    });
    var zl = clear($("zone-list"));
    S.zones.forEach(function (z) { add(zl, opt(z, z)); });

    var tp = clear($("ticket-pick"));
    add(tp, opt("", "— choose a ticket —"));
    S.tickets.slice().reverse().forEach(function (t) { add(tp, opt(t.id, t.id + " · " + t.client + " · " + t.site + " · " + t.state)); });
    tp.value = keepT && S.tickets.some(function (t) { return t.id === keepT; }) ? keepT : "";
    newTerms();
  }

  // ---- board ----
  function loadBoard() {
    return api("GET", "/api/board").then(function (b) {
      var rows = b.rows || [];
      $("board-asof").textContent = new Date(b.asOf).toLocaleString();
      var n = { breached: 0, risk: 0, running: 0, unassigned: 0 };
      var list = clear($("board-list"));
      rows.forEach(function (v) {
        var worst = v.responseClock.state === "breached" || v.resolutionClock.state === "breached" ? "breached" :
          (v.responseClock.state === "at-risk" || v.resolutionClock.state === "at-risk" ? "at-risk" : "running");
        n[worst === "at-risk" ? "risk" : worst]++;
        var cur = v.assignments.length ? v.assignments[v.assignments.length - 1] : null;
        if (!cur) n.unassigned++;
        var card = el("article", "record " + worst);
        var head = add(el("div", "head"), el("span", "id", v.id), el("span", "who2", v.client), el("span", "chip", "P" + v.priority),
          chip(v.responseClock.state, "Response"), chip(v.resolutionClock.state, "Resolution"));
        add(card, head, el("div", "site", v.open.site + (v.open.zone ? " · " + v.open.zone : "") + (v.open.asset ? " · " + v.open.asset : "")),
          el("p", "prob", v.open.problem));
        var dl = el("dl");
        dl.appendChild(fact("Response", clockLine(v.responseClock, v.zone)));
        dl.appendChild(fact("Resolution", clockLine(v.resolutionClock, v.zone)));
        var who = fact("Engineer", cur ? cur.name : "UNASSIGNED");
        if (!cur) who.lastChild.className = "unassigned";
        dl.appendChild(who);
        dl.appendChild(fact("Arrived", fmt(v.received, v.zone) + (v.lateLogged ? " · typed in " + hm(v.logDelayMin) + " later" : "")));
        card.appendChild(dl);
        if (v.escalation > 0) {
          card.appendChild(el("p", "warnline", "Escalation level " + v.escalation + " due — " + v.escalations[v.escalation] + "."));
        }
        var open = el("button", "btn ghost small", "Open " + v.id);
        open.type = "button";
        open.addEventListener("click", function () { current = v.id; $("ticket-pick").value = v.id; show("ticket"); });
        card.appendChild(add(el("div", "btnrow"), open));
        list.appendChild(card);
      });
      $("board-empty").hidden = rows.length > 0;
      var c = clear($("board-counts"));
      add(c, count(n.breached, "breached", "red"), count(n.risk, "at risk", "amber"), count(n.running, "on time", "green"), count(n.unassigned, "unassigned", n.unassigned ? "red" : ""));
    }).catch(fail);
  }
  function count(v, label, cls) { return add(el("div", "c " + (cls || "")), el("div", "n", v), el("div", "l", label)); }
  function fact(k, v) { return add(el("div"), el("dt", "", k), el("dd", "", v)); }
  $("board-refresh").addEventListener("click", loadBoard);

  // ---- new complaint ----
  var newZone = null; // the zone the arrival time field is being read in
  function newTerms() {
    var c = contractById($("new-contract").value);
    newZone = c ? c.calendar.zone : null;
    $("new-terms").textContent = c ? termsText(c, +$("new-priority").value) : "";
    $("new-zone").textContent = c ? "(" + c.zoneLabel + ")" : "";
  }
  $("new-contract").addEventListener("change", function () {
    var c = contractById($("new-contract").value);
    // a time typed (or "Now") under one contract's zone must not be read in another's
    if (newZone && c && c.calendar.zone !== newZone && $("new-received").value) { $("new-received").value = ""; flash("The client's clock zone changed, so the arrival time was cleared. Type it again in " + c.zoneLabel + ".", "warn"); }
    newTerms();
  });
  $("new-priority").addEventListener("change", newTerms);

  document.addEventListener("click", function (e) {
    var b = e.target.closest && e.target.closest("[data-now]");
    if (!b) return;
    var zone = b.dataset.now === "new-received" ? (contractById($("new-contract").value) || {}).calendar : null;
    zone = zone ? zone.zone : (current && S.ticketZone ? S.ticketZone : null);
    if (!zone) { flash(b.dataset.now === "new-received" ? "Choose the client first: the time is read in that contract's zone." : "Open a ticket first.", "bad"); return; }
    $(b.dataset.now).value = nowLocal(zone);
  });

  $("new-form").addEventListener("submit", function (e) {
    e.preventDefault();
    var a = $("new-assign").value;
    var body = {
      contract: $("new-contract").value, priority: +$("new-priority").value, channel: $("new-channel").value,
      received: $("new-received").value, site: $("new-site").value, zone: $("new-zone-name").value, asset: $("new-asset").value,
      problem: $("new-problem").value, reporter: $("new-reporter").value, phone: $("new-phone").value,
      engineer: a.indexOf("e:") === 0 ? a.slice(2) : "", auto: a === "auto"
    };
    if (!body.contract) { flash("Choose the client's contract.", "bad"); return; }
    if (!body.received) { flash("Say when the complaint arrived. The SLA clock starts then.", "bad"); return; }
    api("POST", "/api/ticket", body).then(function (r) {
      ["new-received", "new-site", "new-zone-name", "new-asset", "new-problem", "new-reporter", "new-phone"].forEach(function (id) { $(id).value = ""; });
      current = r.id;
      return loadState().then(function () {
        $("ticket-pick").value = r.id;
        show("ticket");
        flash("Ticket " + r.id + " opened." + (r.warning ? "\n" + r.warning : ""), r.warning ? "warn" : "ok");
      });
    }).catch(fail);
  });

  // ---- one ticket ----
  $("ticket-pick").addEventListener("change", function () { current = $("ticket-pick").value || null; if (current) loadTicket(current); else $("ticket-body").hidden = true; $("ticket-empty").hidden = !!current; });

  function loadTicket(id) {
    return api("GET", "/api/ticket?id=" + encodeURIComponent(id)).then(renderTicket).catch(fail);
  }

  var shownTicket = null;
  function renderTicket(v) {
    var z = v.zone;
    if (shownTicket !== v.id) { // an action half-typed for one ticket must not stay open on the next
      var ds = document.querySelectorAll("details.act");
      for (var q = 0; q < ds.length; q++) ds[q].open = false;
      shownTicket = v.id;
    }
    S.ticketZone = z;
    $("ticket-empty").hidden = true; $("ticket-body").hidden = false;
    var zh = document.querySelectorAll(".zone-hint");
    for (var i = 0; i < zh.length; i++) zh[i].textContent = "(" + v.zoneLabel + ")";
    var cur = v.assignments.length ? v.assignments[v.assignments.length - 1] : null;
    var corrected = {};
    v.corrections.forEach(function (c) { corrected[c.field] = true; });

    var h = clear($("ticket-head"));
    add(h, add(el("p", "record-title"), el("strong", "", v.id + " · " + v.client + " · P" + v.priority + (corrected.priority ? " (corrected)" : "") + (v.voided ? " · VOID: " + v.voided.reason : ""))));
    var dl = el("dl", "facts");
    dl.appendChild(fact("Site", v.open.site + (v.open.zone ? " · zone " + v.open.zone : "")));
    if (v.open.asset) dl.appendChild(fact("Asset", v.open.asset));
    dl.appendChild(fact("Problem", v.open.problem));
    dl.appendChild(fact("Arrived by", v.open.channel));
    dl.appendChild(fact("Complaint arrived" + (corrected.received ? " (corrected)" : ""), fmt(v.received, z)));
    var logged = fact("Typed in", fmt(v.recorded, z) + " — " + hm(v.logDelayMin) + " after it arrived");
    if (v.lateLogged) { logged.lastChild.className = "lateflag"; logged.lastChild.textContent += " (more than " + S.lateLogMinutes + " min: check the arrival time is right)"; }
    dl.appendChild(logged);
    if (v.open.reporter || v.open.phone) dl.appendChild(fact("Reported by", (v.open.reporter || "") + (v.open.phone ? " · +" + v.open.phone : "")));
    var who = fact("Engineer", cur ? cur.name + " — " + cur.reason : "UNASSIGNED");
    if (!cur) who.lastChild.className = "unassigned";
    dl.appendChild(who);
    dl.appendChild(fact("Contract terms", "copied from " + v.open.contract.id + " version " + v.version + (v.open.contract.reference ? " (" + v.open.contract.reference + ")" : "")));
    if (v.responded) dl.appendChild(fact("Response" + (corrected.responded ? " (corrected)" : ""), fmt(v.responded, z) + (v.responseNote ? " — " + v.responseNote : "")));
    if (v.resolved) dl.appendChild(fact("Fixed" + (corrected.resolved ? " (corrected)" : ""), fmt(v.resolved, z) + " — " + v.fix));
    if (v.score) dl.appendChild(fact("Satisfaction", v.score.score + " of 5 (" + v.score.source + ")" + (v.score.comment ? " — " + v.score.comment : "")));
    h.appendChild(dl);

    var cl = clear($("ticket-clocks"));
    [["Response", v.responseClock], ["Resolution", v.resolutionClock]].forEach(function (p) {
      add(cl, add(el("div", "verdict " + p[1].state), el("div", "k", p[0] + " SLA"), el("div", "v", STATE_LABEL[p[1].state] || p[1].state),
        el("div", "sub", clockLine(p[1], z))));
    });

    var es = clear($("ticket-escalation"));
    if (v.escalation > 0) {
      var c = v.open.contract, who2 = v.escalation === 2 ? c.level2 : c.level1;
      var box = el("p", "escal" + (v.escalation === 2 ? " lvl2" : ""),
        "Escalation level " + v.escalation + " is due" + (who2.name ? ", to " + who2.name : "") + ". Status: " + v.escalations[v.escalation] + "." +
        (v.escalation === 2 ? " Level 1 status: " + v.escalations[1] + "." : "") + " Nobody has been told unless someone sent it.");
      es.appendChild(box);
    }

    var open = !v.voided, resolved = !!v.resolved;
    $("act-assign").hidden = !open || resolved;
    $("act-respond").hidden = !open || !!v.responded;
    $("act-resolve").hidden = !open || !v.responded || resolved;
    $("act-csat").hidden = !open || !resolved || !!v.score;
    $("act-correct").hidden = !open;
    $("act-void").hidden = !open;
    var cf = $("correct-field");
    for (var j = 0; j < cf.options.length; j++) cf.options[j].disabled = !v.holders[cf.options[j].value];
    if (!v.holders[cf.value]) cf.value = "received";
    correctFieldChanged();
    $("notice-buttons").hidden = !open;

    var nl = clear($("ticket-notices"));
    (v.links || []).forEach(function (n) {
      var box = el("div", "notice");
      var state = el("span", "state " + (n.sent ? "sent" : "unsent"), n.sent ? "Marked sent " + fmt(n.sent, z) : "Prepared, NOT marked sent");
      add(box, add(el("div", "nh"), el("strong", "", n.id + " · " + (PURPOSE_LABEL[n.purpose] || n.purpose)), el("span", "", "to " + (n.to || "?") + " +" + n.phone), state));
      var pre = el("pre", "", n.text); pre.tabIndex = 0; box.appendChild(pre);
      var row = el("div", "btnrow");
      var a = el("a", "btn ghost small", "Open in WhatsApp"); a.href = n.link; a.target = "_blank"; a.rel = "noopener noreferrer";
      var copy = el("button", "btn ghost small", "Copy text"); copy.type = "button";
      copy.addEventListener("click", function () {
        (navigator.clipboard ? navigator.clipboard.writeText(n.text) : Promise.reject(new Error("no clipboard")))
          .then(function () { flash("Copied " + n.id + "."); }, function () { flash("The browser would not copy; select the text and copy it by hand.", "bad"); });
      });
      add(row, a, copy);
      if (!n.sent) {
        var sent = el("button", "btn primary small", "I have sent " + n.id); sent.type = "button";
        sent.addEventListener("click", function () { act("/api/notice-sent", { notice: n.id }, n.id + " marked sent by you."); });
        row.appendChild(sent);
      }
      box.appendChild(row);
      nl.appendChild(box);
    });

    var superseded = {};
    v.corrections.forEach(function (c) { superseded[c.supersedes] = c.seq; });
    var tl = clear($("ticket-timeline"));
    (v.timeline || []).forEach(function (r) {
      var li = el("li", r.kind === "correct" || r.kind === "void" ? "correct" : "");
      add(li, el("span", "meta", "#" + r.seq + " · written " + fmt(r.recorded, z) + " · hash " + r.hash.slice(0, 12) + "…"));
      var text = el("span", superseded[r.seq] ? "superseded" : (r.kind === "correct" ? "what" : ""), r.text);
      li.appendChild(text);
      if (superseded[r.seq]) li.appendChild(el("span", "", " — superseded by #" + superseded[r.seq]));
      tl.appendChild(li);
    });
  }

  function act(path, body, ok) {
    return api("POST", path, body).then(function () { return loadState(); }).then(function () { return loadTicket(current); })
      .then(function () { flash(ok); }).catch(fail);
  }
  function val(id) { return $(id).value; }

  $("assign-go").addEventListener("click", function () {
    if (!val("assign-engineer")) { flash("Choose an engineer.", "bad"); return; }
    act("/api/assign", { ticket: current, engineer: val("assign-engineer"), reason: val("assign-reason") }, "Assigned. The response clock keeps running until a response is recorded.");
  });
  $("assign-auto").addEventListener("click", function () { act("/api/assign", { ticket: current, auto: true }, "Re-picked by zone."); });
  $("respond-go").addEventListener("click", function () {
    if (!val("respond-at")) { flash("Say when the response happened.", "bad"); return; }
    act("/api/respond", { ticket: current, at: val("respond-at"), note: val("respond-note") }, "Response recorded.").then(function () { $("respond-at").value = ""; $("respond-note").value = ""; });
  });
  $("resolve-go").addEventListener("click", function () {
    if (!val("resolve-at")) { flash("Say when it was fixed.", "bad"); return; }
    act("/api/resolve", { ticket: current, at: val("resolve-at"), note: val("resolve-fix") }, "Fix recorded.").then(function () { $("resolve-at").value = ""; $("resolve-fix").value = ""; });
  });
  $("csat-go").addEventListener("click", function () {
    if (!val("csat-score")) { flash("Choose the score the client gave.", "bad"); return; }
    act("/api/csat", { ticket: current, score: +val("csat-score"), source: val("csat-source"), comment: val("csat-comment") }, "Score recorded.");
  });
  function correctFieldChanged() {
    var p = $("correct-field").value === "priority";
    $("correct-at-field").hidden = p; $("correct-priority-field").hidden = !p;
    $("correct-at").value = ""; // a time typed for one field must not carry over to another
  }
  $("correct-field").addEventListener("change", correctFieldChanged);
  $("correct-go").addEventListener("click", function () {
    var f = val("correct-field");
    if (f !== "priority" && !val("correct-at")) { flash("Give the correct time.", "bad"); return; }
    act("/api/correct", { ticket: current, field: f, at: val("correct-at"), priority: +val("correct-priority"), reason: val("correct-reason") },
      "Correction recorded as a new entry; the original stays in the history.").then(function () { $("correct-reason").value = ""; });
  });
  $("void-go").addEventListener("click", function () {
    if (!val("void-reason").trim()) { flash("Say why the ticket is void.", "bad"); return; }
    act("/api/void", { ticket: current, reason: val("void-reason") }, "Ticket voided. It stays in the log and is counted as void in the report.");
  });
  var nb = document.querySelectorAll("[data-notice]");
  for (var k = 0; k < nb.length; k++) nb[k].addEventListener("click", function (e) {
    var purpose = e.currentTarget.dataset.notice;
    api("POST", "/api/notice", { ticket: current, purpose: purpose }).then(function (n) {
      return loadTicket(current).then(function () { flash(n.id + " prepared. It has NOT been sent: open it in WhatsApp, send it, then mark it sent.", "warn"); });
    }).catch(fail);
  });

  // ---- report ----
  var lastReport = null;
  $("report-go").addEventListener("click", function () {
    var q = "contract=" + encodeURIComponent(val("report-contract")) + "&from=" + encodeURIComponent(val("report-from")) + "&to=" + encodeURIComponent(val("report-to"));
    api("GET", "/api/report?" + q).then(function (r) {
      lastReport = r;
      $("report-csv").href = "/api/report.csv?" + q; $("report-csv").hidden = false; $("report-print").hidden = false;
      renderReport(r);
    }).catch(fail);
  });
  $("report-print").addEventListener("click", function () { window.print(); });

  function pct(t) { return t.percent ? t.percent + "%" : "—"; }
  function judged(t) { return t.met + t.breached; }

  function renderReport(r) {
    var out = clear($("report-out"));
    if (r.broken) out.appendChild(el("p", "broken", "The log fails its integrity check at entry " + r.broken.seq + ". These figures may not be what was recorded."));
    if (!r.clients.length) out.appendChild(el("p", "empty", "No contracts to report on."));
    r.clients.forEach(function (c) {
      var box = el("section", "client");
      add(box, el("h3", "", c.client + " · " + c.contract),
        el("p", "meta2", "Complaints that arrived " + r.from + " to " + r.to + ", judged at " + new Date(r.asOf).toLocaleString() +
          ". " + c.tickets + " ticket(s) counted" + (c.voided ? ", " + c.voided + " void left out" : "") +
          (c.versions.length ? "; contract version(s) " + c.versions.join(", ") : "") + "."));
      if (!c.tickets) { box.appendChild(el("p", "empty", "No tickets in this period. That is not the same as 100% adherence.")); out.appendChild(box); return; }
      var bigs = el("div", "bigs");
      bigs.appendChild(big("Response SLA met", pct(c.response), c.response.met + " of " + judged(c.response) + " judged"));
      bigs.appendChild(big("Resolution SLA met", pct(c.resolution), c.resolution.met + " of " + judged(c.resolution) + " judged"));
      bigs.appendChild(big("Satisfaction", c.scoreAvg ? c.scoreAvg + " / 5" : "—", c.scored + " scored · " + c.unscored + " resolved without a score"));
      box.appendChild(bigs);
      var small = Math.min(judged(c.response), judged(c.resolution));
      if (small > 0 && small < 10) box.appendChild(el("p", "hint", "Only " + small + " ticket(s) judged on one of the clocks: one ticket moves that figure by " + Math.floor(1000 / small) / 10 + " points."));

      var t = table(["Clock", "Met", "Breached", "of which still open", "Pending", "No SLA", "Met %"]);
      [["Response", c.response], ["Resolution", c.resolution]].forEach(function (p) {
        row(t, [p[0], p[1].met, p[1].breached, p[1].openBreached, p[1].pending, p[1].noSla, pct(p[1])]);
      });
      box.appendChild(wrap(t.table));
      var tp = table(["Priority", "Response met / judged", "Response %", "Resolution met / judged", "Resolution %"]);
      c.byPriority.forEach(function (p, i) {
        if (!judged(p[0]) && !judged(p[1]) && !p[0].pending && !p[1].pending && !p[0].noSla) return;
        row(tp, ["P" + (i + 1), p[0].met + " / " + judged(p[0]), pct(p[0]), p[1].met + " / " + judged(p[1]), pct(p[1])]);
      });
      box.appendChild(wrap(tp.table));
      var flags = [];
      if (c.lateLogged) flags.push(c.lateLogged + " ticket(s) typed in more than " + S.lateLogMinutes + " min after the complaint arrived");
      if (c.corrected) flags.push(c.corrected + " ticket(s) carry a correction — see each ticket's history");
      if (flags.length) { var ul = el("ul", "hint"); flags.forEach(function (f) { ul.appendChild(el("li", "", f)); }); box.appendChild(ul); }

      var tr = table(["Ticket", "P", "Arrived", "Response (+ late, wall clock)", "Resolution (+ late, wall clock)", "Score", "Notes"]);
      c.rows.forEach(function (v) {
        var notes = [];
        if (v.voided) notes.push("void: " + v.voided.reason);
        if (v.corrections.length) notes.push(v.corrections.length + " correction(s)");
        if (v.lateLogged) notes.push("typed in " + hm(v.logDelayMin) + " late");
        row(tr, [v.id, "P" + v.priority, fmt(v.received, v.zone), STATE_LABEL[v.responseClock.state] + (v.responseClock.lateBy ? " +" + hm(v.responseClock.lateBy) : ""),
          STATE_LABEL[v.resolutionClock.state] + (v.resolutionClock.lateBy ? " +" + hm(v.resolutionClock.lateBy) : ""), v.score ? v.score.score : "—", notes.join("; ") || "—"]);
      });
      box.appendChild(wrap(tr.table));
      out.appendChild(box);
    });
    out.appendChild(el("p", "head-hash", "Log at the time of this report: " + r.headSeq + " entries, last hash " + (r.head || "(empty log)") +
      ". Give this line to the client with the report; a later copy of the log must contain this entry with this hash."));
  }
  function big(k, v, sub) { return add(el("div", "big"), el("div", "k", k), el("div", "v", v), el("div", "sub", sub)); }
  function table(heads) {
    var t = el("table", "breakdown tally stack"), th = el("thead"), tr = el("tr");
    heads.forEach(function (h, i) { tr.appendChild(el("th", i ? "num" : "", h)); });
    add(t, add(th, tr), el("tbody"));
    return { table: t, heads: heads };
  }
  function row(t, cells) {
    var tr = el("tr");
    cells.forEach(function (c, i) { var td = el("td", i ? "num" : "", c); td.dataset.label = t.heads[i]; tr.appendChild(td); });
    t.table.tBodies[0].appendChild(tr);
  }
  function wrap(t) { var w = el("div", "tablewrap"); w.tabIndex = 0; w.setAttribute("role", "region"); w.setAttribute("aria-label", "table"); w.appendChild(t); return w; }

  // ---- contracts ----
  (function buildContractForm() {
    var wk = $("c-week-rows");
    DAY_ORDER.forEach(function (d) {
      var r = el("div", "dayrow");
      r.appendChild(el("span", "", DAYS[d]));
      ["open", "close"].forEach(function (k) {
        var lab = el("label", "sr", DAYS[d] + (k === "open" ? " opens" : " closes")); lab.htmlFor = "c-" + k + "-" + d;
        var inp = el("input"); inp.type = "text"; inp.id = "c-" + k + "-" + d; inp.placeholder = k === "open" ? "opens 09:00" : "closes 18:00";
        inp.inputMode = "numeric";
        add(r, lab, inp);
      });
      wk.appendChild(r);
    });
    var tr = $("c-terms-rows");
    for (var p = 1; p <= 4; p++) {
      var r = el("div", "dayrow");
      r.appendChild(el("span", "", "P" + p));
      [["resp", "response within"], ["res", "resolution within"]].forEach(function (k) {
        var lab = el("label", "sr", "P" + p + " " + k[1]); lab.htmlFor = "c-" + k[0] + "-" + p;
        var inp = el("input"); inp.type = "text"; inp.id = "c-" + k[0] + "-" + p; inp.placeholder = k[1] + " (h or h:mm)";
        add(r, lab, inp);
      });
      tr.appendChild(r);
    }
  })();
  $("c-always").addEventListener("change", function () { $("c-week").hidden = $("c-always").checked; $("c-holidays-field").hidden = $("c-always").checked; });

  function clockStr(m) { return pad(Math.floor(m / 60)) + ":" + pad(m % 60); }
  function fillContract(c) {
    $("c-id").value = c ? c.id : "";
    $("contract-form-title").textContent = c ? "Change " + c.client + " (" + c.id + ", now version " + c.version + ")" : "Add a contract";
    $("c-client").value = c ? c.client : ""; $("c-ref").value = c ? c.reference || "" : "";
    $("c-zone").value = c ? c.calendar.zone : "IN"; $("c-risk").value = c ? c.atRiskPct : 75;
    $("c-always").checked = c ? c.calendar.always : false;
    $("c-always").dispatchEvent(new Event("change"));
    for (var d = 0; d < 7; d++) {
      var w = c ? c.calendar.week[d] : { open: 0, close: 0 };
      var closed = w.open === 0 && w.close === 0;
      $("c-open-" + d).value = closed ? "" : clockStr(w.open);
      $("c-close-" + d).value = closed ? "" : clockStr(w.close);
    }
    $("c-holidays").value = c && c.calendar.holidays ? c.calendar.holidays.join("\n") : "";
    for (var p = 1; p <= 4; p++) {
      var t = c ? c.terms[p - 1] : { response: 0, resolution: 0 };
      $("c-resp-" + p).value = t.response ? hm(t.response) : ""; $("c-res-" + p).value = t.resolution ? hm(t.resolution) : "";
    }
    $("c-l1-name").value = c ? c.level1.name : ""; $("c-l1-phone").value = c && c.level1.phone ? c.level1.phone : "";
    $("c-l2-name").value = c ? c.level2.name : ""; $("c-l2-phone").value = c && c.level2.phone ? c.level2.phone : "";
  }
  $("c-new").addEventListener("click", function () { fillContract(null); });
  $("contract-form").addEventListener("submit", function (e) {
    e.preventDefault();
    var week = [], terms = [];
    for (var d = 0; d < 7; d++) week.push({ open: val("c-open-" + d), close: val("c-close-" + d) });
    for (var p = 1; p <= 4; p++) terms.push({ response: val("c-resp-" + p), resolution: val("c-res-" + p) });
    var body = { id: val("c-id"), client: val("c-client"), reference: val("c-ref"), zone: val("c-zone"), always: $("c-always").checked,
      week: week, holidays: val("c-holidays"), terms: terms, atRiskPct: parseInt(val("c-risk"), 10) || 0,
      level1: { name: val("c-l1-name"), phone: val("c-l1-phone") }, level2: { name: val("c-l2-name"), phone: val("c-l2-phone") } };
    api("POST", "/api/contract", body).then(function (r) {
      var msg = r.contract.client + " saved as " + r.contract.id + " version " + r.contract.version + ".";
      var older = r.olderOpen || [];
      if (older.length) msg += "\nThese open tickets keep the terms they were opened with: " + older.join(", ") + ". New tickets get version " + r.contract.version + ".";
      return loadState().then(function () { fillContract(contractById(r.contract.id)); flash(msg, older.length ? "warn" : "ok"); });
    }).catch(fail);
  });

  function renderContracts() {
    var list = clear($("contract-list"));
    $("contract-empty").hidden = S.contracts.length > 0;
    S.contracts.forEach(function (c) {
      var card = el("article", "record");
      add(card, add(el("div", "head"), el("span", "id", c.id), el("span", "who2", c.client), el("span", "chip", "version " + c.version)));
      var dl = el("dl");
      var hours = c.calendar.always ? "24x7" : DAY_ORDER.filter(function (d) { var w = c.calendar.week[d]; return !(w.open === 0 && w.close === 0); })
        .map(function (d) { var w = c.calendar.week[d]; return DAYS[d].slice(0, 3) + " " + clockStr(w.open) + "–" + clockStr(w.close); }).join(", ");
      dl.appendChild(fact("Clock", hours + " · " + c.zoneLabel));
      if (!c.calendar.always) dl.appendChild(fact("Holidays", (c.calendar.holidays || []).length ? c.calendar.holidays.join(", ") : "none listed"));
      c.terms.forEach(function (t, i) {
        dl.appendChild(fact("P" + (i + 1), "response " + (t.response ? hm(t.response) : "—") + " · resolution " + (t.resolution ? hm(t.resolution) : "—")));
      });
      dl.appendChild(fact("Escalation", "at " + c.atRiskPct + "%: " + (c.level1.name || "—") + " · breached: " + (c.level2.name || "—")));
      if (c.reference) dl.appendChild(fact("Contract reference", c.reference));
      card.appendChild(dl);
      var edit = el("button", "btn ghost small", "Change " + c.id); edit.type = "button";
      edit.addEventListener("click", function () { fillContract(c); $("contract-form").scrollIntoView(); });
      card.appendChild(add(el("div", "btnrow"), edit));
      list.appendChild(card);
    });
  }

  // ---- engineers ----
  function fillEngineer(g) {
    $("g-id").value = g ? g.id : ""; $("g-name").value = g ? g.name : ""; $("g-phone").value = g && g.phone ? g.phone : "";
    $("g-zones").value = g ? g.zones.join(", ") : ""; $("g-active").checked = g ? g.active : true;
    $("engineer-form-title").textContent = g ? "Change " + g.name + " (" + g.id + ")" : "Add an engineer";
  }
  $("g-new").addEventListener("click", function () { fillEngineer(null); });
  $("engineer-form").addEventListener("submit", function (e) {
    e.preventDefault();
    api("POST", "/api/engineer", { id: val("g-id"), name: val("g-name"), phone: val("g-phone"), zones: val("g-zones"), active: $("g-active").checked })
      .then(function (g) { return loadState().then(function () { fillEngineer(null); flash(g.name + " saved as " + g.id + "."); }); }).catch(fail);
  });
  function renderEngineers() {
    var list = clear($("engineer-list"));
    $("engineer-empty").hidden = S.engineers.length > 0;
    S.engineers.forEach(function (g) {
      var card = el("article", "record");
      add(card, add(el("div", "head"), el("span", "id", g.id), el("span", "who2", g.name), el("span", "chip" + (g.active ? " met" : ""), g.active ? "active" : "inactive")));
      var dl = el("dl");
      dl.appendChild(fact("Zones", g.zones.join(", ")));
      dl.appendChild(fact("Phone", g.phone ? "+" + g.phone : "—"));
      card.appendChild(dl);
      var edit = el("button", "btn ghost small", "Change " + g.name); edit.type = "button";
      edit.addEventListener("click", function () { fillEngineer(g); $("engineer-form").scrollIntoView(); });
      card.appendChild(add(el("div", "btnrow"), edit));
      list.appendChild(card);
    });
  }

  // ---- data ----
  function renderData() {
    var dl = clear($("data-facts"));
    dl.appendChild(fact("Data file", S.dataFile));
    dl.appendChild(fact("Entries in the log", S.entries));
    dl.appendChild(fact("Last entry hash", S.head ? "#" + S.headSeq + " " + S.head : "(empty log)"));
  }
  $("verify-go").addEventListener("click", function () {
    api("GET", "/api/verify").then(function (v) {
      var out = clear($("verify-out"));
      out.appendChild(v.ok ? el("p", "flash", "All " + v.entries + " entries verify: each matches its hash and links to the one before. Last: #" + v.headSeq + " " + (v.head || "")) :
        el("p", "broken", "The chain breaks at entry " + v.break.seq + " (position " + (v.break.index + 1) + "): " + v.break.reason));
      if (v.ok) out.firstChild.dataset.level = "ok";
    }).catch(fail);
  });

  loadState().then(function () { show("board"); }).catch(fail);
})();
