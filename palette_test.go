package main

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestShortcutKeysRoundTrip(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	m, _ := openTestFile(t, "a.txt", "hello\n")
	m.addTab(newAgent("agent", m.cur().Cwd, "", ""))
	for _, file := range []bool{true, false} {
		if !file {
			m.show(0)
		}
		for _, sc := range m.shortcuts() {
			if sc.insert != "" {
				continue
			}
			if got := keyMsgFor(sc.key).String(); got != sc.key {
				t.Errorf("%q comes back as %q", sc.key, got)
			}
		}
	}
}

func TestCtrlTapOpensShortcuts(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	m := newModel(config{startDir: t.TempDir(), fresh: true})
	m.send = func(tea.Msg) {}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	nul := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{0}}

	// Ctrl, then g straight away: just ctrl+g.
	m.onKey(nul)
	m.onKey(tea.KeyMsg{Type: tea.KeyCtrlG})
	m.Update(ctrlTapMsg{m.ctrlSeq})
	if m.overlay != ovNone || m.layoutN != 2 {
		t.Fatalf("ctrl+g: overlay %d panes %d", m.overlay, m.layoutN)
	}

	// Holding Ctrl (repeated presses) never opens it.
	m.ctrlLast = time.Time{}
	m.onKey(nul)
	m.onKey(nul) // a repeat, moments later
	m.Update(ctrlTapMsg{m.ctrlSeq})
	if m.overlay != ovNone {
		t.Fatal("a held ctrl opened Shortcuts")
	}

	// Ctrl still down just after a shortcut never opens it.
	m.ctrlLast = time.Time{}
	m.onKey(tea.KeyMsg{Type: tea.KeyCtrlL})
	m.onKey(nul)
	m.Update(ctrlTapMsg{m.ctrlSeq})
	if m.overlay != ovNone {
		t.Fatal("ctrl held after ctrl+l opened Shortcuts")
	}

	// Ctrl on its own: the modal.
	m.ctrlLast, m.comboAt = time.Time{}, time.Time{}
	_, cmd := m.onKey(nul)
	if cmd == nil {
		t.Fatal("a lone ctrl should start waiting")
	}
	m.Update(ctrlTapMsg{m.ctrlSeq})
	if m.overlay != ovKeys {
		t.Fatal("a lone ctrl should open Shortcuts")
	}
	out := ansi.Strip(m.View())
	for _, want := range []string{"Shortcuts", "THIS AGENT", "ctrl+g", "number of panes"} {
		if !strings.Contains(out, want) {
			t.Errorf("modal missing %q\n%s", want, out)
		}
	}
	// Pressing a shortcut in the modal runs it.
	m.onKey(tea.KeyMsg{Type: tea.KeyCtrlG})
	if m.overlay != ovNone || m.layoutN != 3 {
		t.Fatalf("ctrl+g in the modal: overlay %d panes %d", m.overlay, m.layoutN)
	}
	// Typing filters; enter runs the highlighted one.
	m.onKey(tea.KeyMsg{Type: tea.KeyF1})
	for _, r := range "board" {
		m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if len(m.palItems) == 0 || m.palItems[0].key != "ctrl+o" {
		t.Fatalf("filter 'board': %+v", m.palItems)
	}
	m.onKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.overlay != ovBoard {
		t.Fatalf("enter should run ctrl+o, overlay %d", m.overlay)
	}
	// A /command goes into the message box.
	m.overlay = ovNone
	m.onKey(tea.KeyMsg{Type: tea.KeyF1})
	for _, r := range "/theme" {
		m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.onKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.input.Value() != "/theme " {
		t.Fatalf("command not inserted: %q", m.input.Value())
	}
	// The status line is short now.
	if s := ansi.Strip(m.statusLine()); strings.Count(s, "ctrl+") > 2 {
		t.Errorf("status line still crowded: %q", s)
	}
}
