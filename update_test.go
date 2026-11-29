package main

import (
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestNewerVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.2.1", "0.2.0", true}, {"0.10.0", "0.9.9", true}, {"1.0", "0.99.99", true},
		{"0.2.0", "0.2.0", false}, {"0.2.0", "0.2.1", false}, {"0.2", "0.2.0", false},
	} {
		if got := newerVersion(c.a, c.b); got != c.want {
			t.Errorf("newerVersion(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestUpdateButton(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	m := newModel(config{startDir: t.TempDir(), fresh: true})
	m.send = func(tea.Msg) {}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 32})
	head := func() string { return ansi.Strip(strings.Split(m.View(), "\n")[0]) }

	if strings.Contains(head(), "update") {
		t.Fatal("button shown with no update")
	}
	m.Update(updateCheckMsg{latest: appVersion}) // the same version: nothing
	if m.upd.state != updNone {
		t.Fatalf("same version gave state %d", m.upd.state)
	}
	m.Update(updateCheckMsg{latest: "99.0.0"})
	h := head()
	if !strings.Contains(h, "↑ update v99.0.0") {
		t.Fatalf("header %q", h)
	}
	// A click on the button starts the download.
	x := strings.Index(h, "↑")
	x = ansi.StringWidth(h[:x]) + 1
	if x < m.upd.btnX0 || x >= m.upd.btnX1 {
		t.Fatalf("button drawn at %d, clickable %d–%d", x, m.upd.btnX0, m.upd.btnX1)
	}
	_, cmd := m.Update(tea.MouseMsg{X: x, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if cmd == nil || m.upd.state != updDownloading || !strings.Contains(head(), "updating to v99.0.0") {
		t.Fatalf("click: state %d header %q", m.upd.state, head())
	}
	// Done: the button offers the restart, which waits for running agents.
	m.Update(updateDoneMsg{})
	if !strings.Contains(head(), "↻ restart for v99.0.0") {
		t.Fatalf("ready header %q", head())
	}
	m.cur().Status = stRunning
	if m.pressUpdate(); m.upd.restart {
		t.Fatal("restarted with an agent running")
	}
	m.cur().Status = stIdle
	if m.pressUpdate(); !m.upd.restart {
		t.Fatal("restart didn't happen")
	}
}

func TestUpdateFailedRetries(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	m := newModel(config{startDir: t.TempDir(), fresh: true})
	m.send = func(tea.Msg) {}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 32})
	m.Update(updateCheckMsg{latest: "99.0.0"})
	m.pressUpdate()
	m.Update(updateDoneMsg{err: os.ErrPermission})
	if m.upd.state != updFailed || !strings.Contains(ansi.Strip(m.View()), "update failed") {
		t.Fatalf("state %d", m.upd.state)
	}
	if cmd := m.pressUpdate(); cmd == nil || m.upd.state != updDownloading {
		t.Fatal("retry didn't start")
	}
}
