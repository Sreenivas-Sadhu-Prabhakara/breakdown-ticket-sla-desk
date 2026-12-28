package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/sreenivas-sadhu-prabhakara/breakdown-ticket-sla-desk/internal/desk"
)

func newTestServer(t *testing.T, path string, now string) *Server {
	t.Helper()
	store, err := OpenStore(path)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	ui := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<!DOCTYPE html><title>t</title>")}}
	srv := NewServer(store, ui)
	at, _ := desk.ParseLocal(now, desk.India)
	srv.now = func() time.Time { return at }
	return srv
}

func do(t *testing.T, srv *Server, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func ok(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

var contractBody = map[string]any{
	"client": "Sample Towers", "zone": "IN", "atRiskPct": 75,
	"week": []map[string]string{{}, {"open": "09:00", "close": "18:00"}, {"open": "09:00", "close": "18:00"}, {"open": "09:00", "close": "18:00"},
		{"open": "09:00", "close": "18:00"}, {"open": "09:00", "close": "18:00"}, {"open": "09:00", "close": "13:00"}},
	"holidays": "2027-01-01",
	"terms":    []map[string]string{{"response": "2", "resolution": "8"}, {"response": "4", "resolution": "16"}, {"response": "8"}, {}},
	"level1":   map[string]string{"name": "Supervisor", "phone": "91 90000 00001"},
	"level2":   map[string]string{"name": "Manager", "phone": "91 90000 00002"},
}

func TestWholeFlowOverHTTPAndAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "desk.json")
	srv := newTestServer(t, path, "2026-12-28T10:05")
	ok(t, do(t, srv, "POST", "/api/contract", contractBody))
	ok(t, do(t, srv, "POST", "/api/engineer", map[string]any{"name": "Ravi", "phone": "919000000011", "zones": "Andheri East, Powai", "active": true}))
	r := ok(t, do(t, srv, "POST", "/api/ticket", map[string]any{"contract": "C-001", "priority": 1, "channel": "whatsapp",
		"received": "2026-12-28T10:00", "site": "Tower B", "zone": "powai", "problem": "Lift stuck", "phone": "91 98200 12345", "auto": true}))
	if r["id"] != "T-0001" || r["warning"] != "" {
		t.Fatalf("%v", r)
	}
	ok(t, do(t, srv, "POST", "/api/respond", map[string]any{"ticket": "T-0001", "at": "2026-12-28T10:05", "note": "on phone"}))
	n := ok(t, do(t, srv, "POST", "/api/notice", map[string]any{"ticket": "T-0001", "purpose": "ack"}))
	if !strings.HasPrefix(n["link"].(string), "https://wa.me/919820012345?text=") || n["sent"] != nil {
		t.Fatalf("%v", n)
	}

	// Restart on the same file: everything is still there and still verifies.
	srv2 := newTestServer(t, path, "2026-12-28T13:00")
	v := ok(t, do(t, srv2, "GET", "/api/ticket?id=T-0001", nil))
	rc := v["responseClock"].(map[string]any)
	if rc["state"] != "met" {
		t.Fatalf("after restart: %v", rc)
	}
	if res := v["resolutionClock"].(map[string]any); res["state"] != "running" {
		t.Fatalf("%v", res)
	}
	if vr := ok(t, do(t, srv2, "GET", "/api/verify", nil)); vr["ok"] != true {
		t.Fatalf("%v", vr)
	}
	rep := do(t, srv2, "GET", "/api/report.csv?from=2026-12-01&to=2026-12-31", nil)
	if rep.Code != 200 || !strings.Contains(rep.Header().Get("Content-Disposition"), "sla-report-2026-12-01-to-2026-12-31.csv") ||
		strings.Contains(rep.Body.String(), "919820012345") {
		t.Fatalf("csv %d %s", rep.Code, rep.Body.String())
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("data file mode %v", info.Mode().Perm())
	}
}

func TestRefusalsLeaveTheFileUntouched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "desk.json")
	srv := newTestServer(t, path, "2026-12-28T10:05")
	ok(t, do(t, srv, "POST", "/api/contract", contractBody))
	before, _ := os.ReadFile(path)
	for _, c := range []struct {
		path string
		body map[string]any
	}{
		{"/api/ticket", map[string]any{"contract": "C-001", "priority": 1, "channel": "whatsapp", "received": "2026-12-28T11:00", "site": "x", "problem": "y"}},
		{"/api/ticket", map[string]any{"contract": "C-001", "priority": 1, "channel": "pigeon", "received": "2026-12-28T10:00", "site": "x", "problem": "y"}},
		{"/api/ticket", map[string]any{"contract": "", "priority": 1, "channel": "call", "received": "2026-12-28T10:00", "site": "x", "problem": "y"}},
		{"/api/contract", map[string]any{"client": "Other", "zone": "IN", "always": true, "atRiskPct": 75, "terms": []map[string]string{{"response": "1.5"}, {}, {}, {}}}},
		{"/api/respond", map[string]any{"ticket": "T-0404", "at": "2026-12-28T10:00"}},
	} {
		rec := do(t, srv, "POST", c.path, c.body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s %v: %d %s", c.path, c.body, rec.Code, rec.Body.String())
		}
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("a refused change altered the file")
	}
}

func TestUnknownFieldsAndNonJSONPostsAreRefused(t *testing.T) {
	srv := newTestServer(t, filepath.Join(t.TempDir(), "d.json"), "2026-12-28T10:05")
	if rec := do(t, srv, "POST", "/api/void", map[string]any{"ticket": "T-0001", "reason": "x", "extra": 1}); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
	req := httptest.NewRequest("POST", "/api/void", strings.NewReader("ticket=T-0001"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatal(rec.Code)
	}
}

func TestDamagedFilesAreRefusedNotOpenedEmpty(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"empty.json":   "",
		"cut.json":     `{"format":"breakdown-ticket-sla-desk/v1","entries":[{"v":"sla-de`,
		"foreign.json": `{"permits":[]}`,
	} {
		p := filepath.Join(dir, name)
		_ = os.WriteFile(p, []byte(content), 0o600)
		if _, err := OpenStore(p); err == nil {
			t.Errorf("%s opened", name)
		}
	}
}

func TestBrokenChainOpensReadOnlyAndSaysWhere(t *testing.T) {
	path := filepath.Join(t.TempDir(), "desk.json")
	srv := newTestServer(t, path, "2026-12-28T10:05")
	ok(t, do(t, srv, "POST", "/api/contract", contractBody))
	ok(t, do(t, srv, "POST", "/api/ticket", map[string]any{"contract": "C-001", "priority": 1, "channel": "call",
		"received": "2026-12-28T10:00", "site": "Tower B", "problem": "Lift stuck"}))
	raw, _ := os.ReadFile(path)
	forged := strings.Replace(string(raw), `"priority": 1`, `"priority": 3`, 1)
	if forged == string(raw) {
		t.Fatal("nothing to forge")
	}
	_ = os.WriteFile(path, []byte(forged), 0o600)
	srv2 := newTestServer(t, path, "2026-12-28T11:00")
	st := ok(t, do(t, srv2, "GET", "/api/state", nil))
	if st["broken"] == nil {
		t.Fatal("the break is not reported")
	}
	if rec := do(t, srv2, "POST", "/api/void", map[string]any{"ticket": "T-0001", "reason": "x"}); rec.Code != 400 || !strings.Contains(rec.Body.String(), "integrity") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}
