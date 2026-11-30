package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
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

// LIVE=1 go test -run LiveParallel -v  — a two-file plan split into
// workers in worktrees, merged back into the folder.
func TestLiveParallel(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("set LIVE=1")
	}
	m, a, repo, _ := splitRepo(t)
	startTurn = (*Agent).start // a real claude this time
	msgs := make(chan tea.Msg, 256)
	m.send = func(x tea.Msg) { msgs <- x }
	runBackground = func(work func() func() tea.Cmd) tea.Cmd {
		go func() { msgs <- bgDoneMsg{work()} }()
		return nil
	}
	a.Model, a.Effort, a.SessionID, a.Phase, a.Plan = "haiku", "low", "", phasePlan, nil
	a.Mode = "acceptEdits"

	pump := func(until func() bool) {
		deadline := time.After(300 * time.Second)
		for !until() {
			select {
			case x := <-msgs:
				m.Update(x)
				for _, w := range m.tabs {
					if len(w.Asks) > 0 { // a worker's git diff and the like
						m.answer(w, "once")
					}
				}
				if a.pick() != nil {
					m.show(m.tabIndex(a))
					m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("b")})
				}
			case <-deadline:
				for _, w := range m.tabs {
					for _, l := range w.Lines {
						t.Logf("%s %-5s %q", w.Name, l.Kind, ansi.Truncate(l.Text, 200, "…"))
					}
				}
				m.shutdown()
				t.Fatal("timeout")
			}
		}
	}
	m.run(a, "Plan this, don't change anything yet: in a.txt change the line `one` to `ONE-A`, "+
		"and in b.txt change the line `ten` to `TEN-B`. Two separate steps.", true)
	pump(func() bool { return !a.running() && a.Status != stRunning && a.Phase == phaseBuild })
	if !a.planReady {
		t.Fatalf("no plan: %+v", a.Lines)
	}
	m.command("/parallel 2")
	pump(func() bool { return a.reviewReady || (a.Split == nil && !a.running() && !a.splitting && a.busy == "") })
	for _, l := range a.Lines {
		t.Logf("%-5s %q", l.Kind, l.Text)
	}
	if !a.reviewReady {
		t.Fatal("didn't split and merge")
	}
	if !strings.Contains(readFile(t, repo+"/a.txt"), "ONE-A") || !strings.Contains(readFile(t, repo+"/b.txt"), "TEN-B") {
		t.Fatalf("a=%q b=%q", readFile(t, repo+"/a.txt"), readFile(t, repo+"/b.txt"))
	}
}

// LIVE=1 go test -run LiveOffer -v  — a two-part message sent while
// implementing is checked, offered as a split, and run in parallel.
func TestLiveOffer(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("set LIVE=1")
	}
	m, a, repo, _ := splitRepo(t)
	startTurn = (*Agent).start
	msgs := make(chan tea.Msg, 256)
	m.send = func(x tea.Msg) { msgs <- x }
	runBackground = func(work func() func() tea.Cmd) tea.Cmd {
		go func() { msgs <- bgDoneMsg{work()} }()
		return nil
	}
	a.Model, a.Effort, a.SessionID, a.Plan = "haiku", "low", "", nil
	offered := false
	pump := func(until func() bool) {
		deadline := time.After(300 * time.Second)
		for !until() {
			select {
			case x := <-msgs:
				m.Update(x)
				for _, w := range m.tabs {
					if len(w.Asks) > 0 {
						m.answer(w, "once")
					}
				}
				if len(a.offer) > 0 {
					offered = true
					m.show(m.tabIndex(a))
					m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
				}
			case <-deadline:
				for _, w := range m.tabs {
					for _, l := range w.Lines {
						t.Logf("%s %-5s %q", w.Name, l.Kind, ansi.Truncate(l.Text, 200, "…"))
					}
				}
				m.shutdown()
				t.Fatal("timeout")
			}
		}
	}
	m.submit(a, "In a.txt change the line `one` to `ONE-A`, and also add a new file docs/notes.md with a short note "+
		"saying the project counts from one to ten. These are separate jobs.")
	pump(func() bool { return a.reviewReady || (!offered && !a.splitting && !a.running() && a.busy == "") })
	for _, l := range a.Lines {
		t.Logf("%-5s %q", l.Kind, ansi.Truncate(l.Text, 300, "…"))
	}
	if !offered || !a.reviewReady {
		t.Fatalf("offered=%v reviewReady=%v", offered, a.reviewReady)
	}
	if !strings.Contains(readFile(t, repo+"/a.txt"), "ONE-A") {
		t.Fatal("a.txt not merged")
	}
	if _, err := os.Stat(repo + "/docs/notes.md"); err != nil {
		t.Fatal("notes.md not merged")
	}
}

// LIVE=1 go test -run LiveQuestion -v  — AskUserQuestion shows a question
// card, and the option picked reaches the agent.
func TestLiveQuestion(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("set LIVE=1")
	}
	os.Setenv("FOREMAN_HOME", t.TempDir())
	msgs := make(chan tea.Msg, 256)
	m := newModel(config{startDir: t.TempDir(), fresh: true})
	m.send = func(x tea.Msg) { msgs <- x }
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a := m.cur()
	a.Model, a.Phase, a.Effort = "haiku", phaseBuild, "low"

	m.run(a, "Use the AskUserQuestion tool to ask me which colour I prefer, with exactly two options: Red and Blue. Then reply with only the colour I picked, in capitals.", true)
	asked := false
	deadline := time.After(120 * time.Second)
	for {
		select {
		case x := <-msgs:
			m.Update(x)
			if a.question() != nil {
				asked = true
				screen := ansi.Strip(m.View())
				i := strings.Index(screen, "Blue")
				if i < 0 {
					t.Fatalf("no Blue option:\n%s", screen)
				}
				for n, o := range a.question().q().Options {
					if strings.Contains(o.Label, "Blue") {
						m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{rune('1' + n)}})
					}
				}
			}
			if _, ok := x.(agentDoneMsg); ok {
				var last string
				for _, l := range a.Lines {
					if l.Kind == "ai" {
						last = l.Text
					}
				}
				if !asked || !strings.Contains(last, "BLUE") {
					for _, l := range a.Lines {
						t.Logf("%-5s %q", l.Kind, l.Text)
					}
					t.Fatalf("asked=%v last=%q", asked, last)
				}
				return
			}
		case <-deadline:
			t.Fatal("timeout")
		}
	}
}

// LIVE=1 FAKE_MCP=<path to a stdio MCP server whose pick_colour tool asks
// for a colour> go test -run LiveElicitation -v  — an MCP server's input
// request shows on the card, and the answer reaches the server.
func TestLiveElicitation(t *testing.T) {
	server := os.Getenv("FAKE_MCP")
	if os.Getenv("LIVE") == "" || server == "" {
		t.Skip("set LIVE=1 and FAKE_MCP")
	}
	os.Setenv("FOREMAN_HOME", t.TempDir())
	dir := t.TempDir()
	os.MkdirAll(dir+"/.claude", 0o755)
	cfg, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"fake": map[string]any{"command": server}}})
	os.WriteFile(dir+"/.mcp.json", cfg, 0o644)
	os.WriteFile(dir+"/.claude/settings.local.json", []byte(`{"enableAllProjectMcpServers": true, "permissions": {"allow": ["mcp__fake__pick_colour"]}}`), 0o644)
	msgs := make(chan tea.Msg, 256)
	m := newModel(config{startDir: dir, fresh: true})
	m.send = func(x tea.Msg) { msgs <- x }
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a := m.cur()
	a.Model, a.Phase, a.Effort = "haiku", phaseBuild, "low"

	m.run(a, "Call the pick_colour tool from the fake MCP server, then reply with only what it returned.", true)
	asked := false
	deadline := time.After(150 * time.Second)
	for {
		select {
		case x := <-msgs:
			m.Update(x)
			if s := a.question(); s != nil && s.Elicit != nil {
				asked = true
				m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")}) // blue
			} else if len(a.Asks) > 0 {
				m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
			}
			if _, ok := x.(agentDoneMsg); ok {
				var all []string
				for _, l := range a.Lines {
					all = append(all, l.Kind+" "+l.Text)
				}
				if !asked || !strings.Contains(strings.Join(all, "\n"), "picked blue") {
					t.Fatalf("asked=%v\n%s", asked, strings.Join(all, "\n"))
				}
				return
			}
		case <-deadline:
			t.Fatal("timeout")
		}
	}
}
