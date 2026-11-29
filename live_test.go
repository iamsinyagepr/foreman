package main

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// LIVE=1 go test -run Live -v  — drives the real claude CLI (uses a little usage).
func TestLiveTwoTurnsAndInterrupt(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("set LIVE=1")
	}
	os.Setenv("FOREMAN_HOME", t.TempDir())
	msgs := make(chan tea.Msg, 256)
	m := newModel(config{startDir: t.TempDir(), fresh: true, planPrompt: true})
	m.send = func(x tea.Msg) { msgs <- x }
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a := m.cur()
	a.Model = "haiku"

	wait := func() {
		deadline := time.After(120 * time.Second)
		for {
			select {
			case x := <-msgs:
				m.Update(x)
				if _, ok := x.(agentDoneMsg); ok {
					return
				}
			case <-deadline:
				t.Fatal("timeout")
			}
		}
	}
	m.run(a, "Remember the number 41. Reply with just: noted", true)
	wait()
	if a.SessionID == "" || a.Usage.Turns != 1 {
		t.Fatalf("turn 1: sid=%q usage=%+v lines=%+v", a.SessionID, a.Usage, a.Lines)
	}
	sid := a.SessionID
	m.run(a, "What number did I ask you to remember, plus one? Reply with just the number.", true)
	wait()
	var last string
	for _, l := range a.Lines {
		if l.Kind == "ai" {
			last = l.Text
		}
	}
	if !strings.Contains(last, "42") || a.SessionID != sid {
		t.Fatalf("resume failed: %q sid %s→%s", last, sid, a.SessionID)
	}
	if len(m.ledger) != 2 || len(loadLedger()) != 2 {
		t.Fatalf("ledger mem=%d disk=%d", len(m.ledger), len(loadLedger()))
	}

	// interrupt
	m.run(a, "Use the Bash tool to run: sleep 30 (or ping -n 30 127.0.0.1). Then say done.", true)
	time.Sleep(6 * time.Second)
	m.onKey(tea.KeyMsg{Type: tea.KeyEsc})
	start := time.Now()
	wait()
	if a.running() || time.Since(start) > 10*time.Second {
		t.Fatalf("interrupt did not stop the turn quickly: %v", time.Since(start))
	}
	t.Logf("limits=%v cost=%s lines=%d", m.limits, fmtUSD(a.Usage.CostMicros), len(a.Lines))
	for _, l := range a.Lines {
		t.Logf("%-5s %q", l.Kind, l.Text)
	}
}

// LIVE=1 go test -run LivePermission -v  — a tool the mode doesn't allow
// shows a card, and allowing it lets the turn run the tool.
func TestLivePermissionCard(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("set LIVE=1")
	}
	os.Setenv("FOREMAN_HOME", t.TempDir())
	dir := t.TempDir()
	msgs := make(chan tea.Msg, 256)
	m := newModel(config{startDir: dir, fresh: true})
	m.send = func(x tea.Msg) { msgs <- x }
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a := m.cur()
	a.Model, a.Mode, a.Phase, a.Effort = "haiku", "default", phaseBuild, "low"

	m.run(a, "Use the Bash tool to run exactly: echo card-ok > card.txt  Then reply done.", true)
	asked := false
	deadline := time.After(120 * time.Second)
	for {
		select {
		case x := <-msgs:
			m.Update(x)
			if len(a.Asks) > 0 {
				asked = true
				m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
			}
			if _, ok := x.(agentDoneMsg); ok {
				b, _ := os.ReadFile(dir + "/card.txt")
				if !asked || !strings.Contains(string(b), "card-ok") {
					for _, l := range a.Lines {
						t.Logf("%-5s %q", l.Kind, l.Text)
					}
					t.Fatalf("asked=%v file=%q", asked, b)
				}
				return
			}
		case <-deadline:
			t.Fatal("timeout")
		}
	}
}
