package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestParseChecklist(t *testing.T) {
	p := parseChecklist("Plan:\n- [x] read schema\n- [~] add migration\n- [ ] write tests\nok")
	if len(p) != 3 || p[0].State != planDone || p[1].State != planActive || p[2].State != planPending {
		t.Fatalf("got %+v", p)
	}
	if parseChecklist("- [ ] lonely") != nil {
		t.Fatal("single item should not count as a plan")
	}
}

func TestMoneyIsIntegerMicros(t *testing.T) {
	var u Usage
	for i := 0; i < 10; i++ {
		u.add(Usage{CostMicros: micros(0.1)})
	}
	if u.CostMicros != 1_000_000 || fmtUSD(u.CostMicros) != "$1.00" {
		t.Fatalf("got %d %s", u.CostMicros, fmtUSD(u.CostMicros))
	}
}

// Real event shapes captured from claude 2.1.x stream-json.
var sample = []string{
	`{"type":"system","subtype":"init","session_id":"sess-1","model":"claude-haiku-5-5","permissionMode":"acceptEdits"}`,
	`{"type":"assistant","message":{"content":[{"type":"text","text":"Plan:\n- [~] look\n- [ ] fix"}],"usage":{"input_tokens":2,"cache_creation_input_tokens":100,"cache_read_input_tokens":900,"output_tokens":4}},"parent_tool_use_id":null}`,
	`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test ./..."}}]},"parent_tool_use_id":null}`,
	`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok  pkg\nok  pkg2","is_error":false}]},"parent_tool_use_id":null}`,
	`{"type":"rate_limit_event","rate_limit_info":{"unifiedWindows":{"five_hour":{"utilization":0.3,"resetsAt":1795911000,"status":"allowed"},"seven_day":{"utilization":0.15,"resetsAt":1796464800,"status":"allowed"}}}}`,
	`{"type":"result","subtype":"success","is_error":false,"duration_ms":1577,"session_id":"sess-1","total_cost_usd":0.00288763,"usage":{"input_tokens":2,"cache_creation_input_tokens":13676,"cache_read_input_tokens":15023,"output_tokens":4},"modelUsage":{"claude-haiku-5-5":{"costUSD":0.00288763}},"permission_denials":[{"tool_name":"Write"}]}`,
}

func TestApplyAndRender(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	m := newModel(config{startDir: t.TempDir(), fresh: true})
	m.send = func(tea.Msg) {}
	a := m.cur()
	a.add(Line{Kind: "you", Text: "fix the tests"})
	a.add(Line{Kind: "ai", Text: "## Summary\nThe **parser** is in `events.go`:\n- one\n- two\n```go\nfunc x() {}\n```"})
	a.Status = stRunning
	for _, s := range sample {
		var ev rawEvent
		if err := json.Unmarshal([]byte(s), &ev); err != nil {
			t.Fatal(err)
		}
		m.Update(agentEventMsg{agent: a, gen: a.gen, ev: ev})
	}
	if a.SessionID != "sess-1" || len(a.Plan) != 2 || a.Usage.CostMicros != 2888 || m.limits["five_hour"].Utilization != 0.3 {
		t.Fatalf("state: sid=%q plan=%v cost=%d limits=%v", a.SessionID, a.Plan, a.Usage.CostMicros, m.limits)
	}
	if len(m.ledger) != 1 {
		t.Fatalf("ledger %d", len(m.ledger))
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 32})
	out := ansi.Strip(m.View())
	for _, want := range []string{"foreman", "5h 30%", "fix the tests", "Bash", "go test", "(+1 lines)", "permission denied for Write in acceptEdits", "Plan 0/2", "► look"} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q", want)
		}
	}
	if os.Getenv("SHOW") != "" {
		t.Log("\n" + out)
		for _, ov := range []int{ovUsage, ovBoard, ovHelp} {
			m.overlay = ov
			t.Log("\n" + ansi.Strip(m.View()))
		}
		m.overlay = ovNone
		m.openForm()
		t.Log("\n" + ansi.Strip(m.View()))
	}
	if lines := strings.Count(out, "\n") + 1; lines != 32 {
		t.Errorf("view is %d lines, want 32", lines)
	}
}

func TestLimitDeltasColorsAndBlink(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	m := newModel(config{startDir: t.TempDir(), fresh: true})
	a := m.cur()
	r5, r7 := int64(1795911000), int64(1796464800)
	m.absorbLimits(a, map[string]RateWindow{"five_hour": {Utilization: 0.30, ResetsAt: r5}})
	if a.pend5h != 0 {
		t.Fatalf("first reading has no baseline, got %v", a.pend5h)
	}
	m.absorbLimits(a, map[string]RateWindow{"five_hour": {Utilization: 0.34, ResetsAt: r5}, "seven_day": {Utilization: 0.10, ResetsAt: r7}})
	m.absorbLimits(a, map[string]RateWindow{"five_hour": {Utilization: 0.02, ResetsAt: r5 + 5*3600}, "seven_day": {Utilization: 0.12, ResetsAt: r7}})
	if fmtPct(a.pend5h) != "6%" || fmtPct(a.pend7d) != "2%" {
		t.Fatalf("pend 5h=%v 7d=%v", a.pend5h, a.pend7d)
	}
	var ev rawEvent
	json.Unmarshal([]byte(`{"type":"result","subtype":"success","total_cost_usd":0.01}`), &ev)
	entry, _ := a.apply(ev)
	if entry.Usage.Pct5h != a.Usage.Pct5h || a.pend5h != 0 || entry.TabID != a.ID {
		t.Fatalf("entry %+v", entry)
	}

	b := newAgent("two", a.Cwd, "", "")
	m.addTab(b)
	if b.Color == a.Color {
		t.Fatal("second tab should get its own color")
	}

	m.Init()
	_, cmd := m.Update(textarea.Blink())
	if cmd == nil {
		t.Fatal("cursor did not start blinking")
	}
	before := m.input.Cursor.Blink
	msg := cmd()
	m.Update(msg)
	if m.input.Cursor.Blink == before {
		t.Fatal("cursor did not toggle after one blink interval")
	}
}

func TestTwoTabRender(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	m := newModel(config{startDir: t.TempDir(), fresh: true})
	m.send = func(tea.Msg) {}
	m.limits = map[string]RateWindow{"five_hour": {Utilization: 0.38, ResetsAt: time.Now().Add(2 * time.Hour).Unix()}, "seven_day": {Utilization: 0.16, ResetsAt: time.Now().Add(80 * time.Hour).Unix()}}
	m.cur().Name = "backend"
	b := newAgent("manager", m.cur().Cwd, "", "")
	m.addTab(b)
	m.ledger = []LedgerEntry{{At: time.Now(), TabID: m.cur().ID, Tab: "backend", Usage: Usage{Turns: 3, Pct5h: 0.05, Pct7d: 0.02}}, {At: time.Now(), TabID: b.ID, Tab: "manager", Usage: Usage{Turns: 1, Pct5h: 0.01, Pct7d: 0.01}}}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.switchTo(1)
	out := ansi.Strip(m.View())
	for _, want := range []string{"► 2 manager", "5h 38%", "week 16%", "» message 2 manager", "resets in"} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q", want)
		}
	}
	m.overlay = ovUsage
	u := ansi.Strip(m.View())
	for _, want := range []string{"5-hour", "38%", "6%  of the 5-hour limit · 4 turns", "backend", "manager"} {
		if !strings.Contains(u, want) {
			t.Errorf("usage missing %q", want)
		}
	}
	if os.Getenv("SHOW") != "" {
		m.overlay = ovNone
		t.Log("\n" + out + "\n" + u)
	}
}

func TestProfilesDontCollide(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	defer func() { profile = "" }()
	// Pretend another live process (this test's parent) holds the default profile.
	os.WriteFile(lockPath(""), []byte(strconv.Itoa(os.Getppid())), 0o644)
	p, err := pickProfile("", false)
	if err != nil || p != "2" {
		t.Fatalf("got %q %v, want profile 2", p, err)
	}
	if _, err := pickProfile("", true); err == nil {
		t.Fatal("explicit default should be refused while held")
	}
	// A stale lock from a dead pid is taken over.
	os.WriteFile(lockPath("7"), []byte("999999"), 0o644)
	if _, err := pickProfile("7", true); err != nil {
		t.Fatalf("stale lock: %v", err)
	}
	profile = "2"
	if filepath.Base(statePath()) != "state-2.json" || appTitle() != "foreman 2" {
		t.Fatal(statePath(), appTitle())
	}
}

func TestInlineMarkdown(t *testing.T) {
	got := ansi.Strip(inlineMD("see **`/usage`** and **bold** or `code`", sText))
	if got != "see /usage and bold or code" {
		t.Fatalf("got %q", got)
	}
}

func TestPanes(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	m := newModel(config{startDir: t.TempDir(), fresh: true})
	m.send = func(tea.Msg) {}
	m.cur().Name = "backend"
	for _, n := range []string{"manager", "docs"} {
		m.addTab(newAgent(n, m.cur().Cwd, "", "acceptEdits"))
	}
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 38})
	m.tabs[1].add(Line{Kind: "ai", Text: "manager says **hi**"})
	m.tabs[2].Status = stRunning
	m.tabs[2].Activity = "Bash go test ./..."

	m.setLayout(4)
	if len(m.panes) != 4 || m.panes[0] != m.tabs[0] || m.panes[1] != m.tabs[1] || m.panes[2] != m.tabs[2] || m.panes[3] != nil {
		t.Fatalf("panes %v", m.panes)
	}
	m.stepPane(1)
	if m.cur() != m.tabs[1] || m.focus != 1 {
		t.Fatalf("focus %d active %s", m.focus, m.cur().Name)
	}
	// Clicking pane 3 (bottom-left) focuses docs.
	r := m.paneRects()[2]
	m.Update(tea.MouseMsg{X: r.x + 2, Y: r.y + 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if m.cur().Name != "docs" {
		t.Fatalf("click focused %s", m.cur().Name)
	}
	out := ansi.Strip(m.View())
	for _, want := range []string{"1 backend", "2 manager", "► 3 docs", "empty pane", "manager says hi", "working", "» message 3 docs"} {
		if !strings.Contains(out, want) {
			t.Errorf("4-pane view missing %q", want)
		}
	}
	if lines := strings.Count(out, "\n") + 1; lines != 38 {
		t.Errorf("view is %d lines, want 38", lines)
	}

	m.setLayout(2)
	if len(m.panes) != 2 || m.cur().Name != "docs" || !m.visible(m.cur()) {
		t.Fatalf("shrink lost the active tab: %v", m.panes)
	}

	// Mode cycling and the model picker.
	a := m.cur()
	m.onKey(tea.KeyMsg{Type: tea.KeyShiftTab})
	if a.Mode != "plan" {
		t.Fatalf("mode %s", a.Mode)
	}
	m.onKey(tea.KeyMsg{Type: tea.KeyCtrlE})
	m.onKey(tea.KeyMsg{Type: tea.KeyDown})
	m.onKey(tea.KeyMsg{Type: tea.KeyDown})
	pick := ansi.Strip(m.View())
	m.onKey(tea.KeyMsg{Type: tea.KeyEnter})
	if a.Model != "sonnet" || m.overlay != ovNone {
		t.Fatalf("model %q overlay %d", a.Model, m.overlay)
	}

	// Layout survives a restart.
	m.save()
	m2 := newModel(config{startDir: m.cfg.startDir})
	if m2.layoutN != 2 || m2.panes[0] == nil || m2.panes[1] == nil {
		t.Fatalf("restored layout %d %v", m2.layoutN, m2.panes)
	}
	if os.Getenv("SHOW") != "" {
		m.setLayout(4)
		t.Log("\n" + out + "\n" + ansi.Strip(m.View()) + "\n" + pick)
	}
}

func TestWindowsNulKeysIgnoredAndTabMovesPanes(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	m := newModel(config{startDir: t.TempDir(), fresh: true})
	m.addTab(newAgent("two", m.cur().Cwd, "", ""))
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 38})
	m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{0}})
	m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("hi")})
	if v := m.input.Value(); v != "hi" {
		t.Fatalf("input %q", v)
	}
	m.setLayout(2)
	m.onKey(tea.KeyMsg{Type: tea.KeyTab})
	if m.focus != 1 || m.cur().Name != "two" {
		t.Fatalf("tab: focus %d %s", m.focus, m.cur().Name)
	}
}
