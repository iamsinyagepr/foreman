package main

import (
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// clickText clicks the first cell of text on screen row y.
func clickText(t *testing.T, m *model, y int, text string) {
	t.Helper()
	rows := strings.Split(ansi.Strip(m.View()), "\n")
	i := strings.Index(rows[y], text)
	if i < 0 {
		t.Fatalf("%q not on row %d: %q", text, y, rows[y])
	}
	x := ansi.StringWidth(rows[y][:i])
	m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
}

func TestClickTabsAndChips(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	dir := t.TempDir()
	m := newModel(config{startDir: dir, fresh: true})
	m.send = func(tea.Msg) {}
	m.addTab(newAgent("second", dir, "", "acceptEdits"))
	m.addTab(newAgent("third", dir, "", "acceptEdits"))
	m.normalize()
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 36})

	// Tabs switch on a click.
	clickText(t, m, 1, "third")
	if m.cur().Name != "third" {
		t.Fatalf("clicked third, active is %s", m.cur().Name)
	}
	clickText(t, m, 1, "second")
	if m.cur().Name != "second" {
		t.Fatalf("clicked second, active is %s", m.cur().Name)
	}
	a := m.cur()

	// The message box's chips step the model, the mode and the effort.
	in := 2 + m.areaH()
	clickText(t, m, in, "default")
	if a.Model != "opus" {
		t.Fatalf("model chip: %q", a.Model)
	}
	clickText(t, m, in, "medium effort")
	if a.Effort != "high" {
		t.Fatalf("effort chip: %q", a.Effort)
	}
	clickText(t, m, in, " plan ") // planning shows plan; a click sets the mode to implement in
	if a.Mode != "plan" {
		t.Fatalf("mode chip: %q", a.Mode)
	}

	// So do the pane's footer and the status line.
	clickText(t, m, 1+m.areaH(), "opus")
	if a.Model != "sonnet" {
		t.Fatalf("pane footer model chip: %q", a.Model)
	}
	m.flash = "" // the status line shows notes for a few seconds instead
	clickText(t, m, m.h-1, "/mode plan")
	if a.Mode != "bypassPermissions" {
		t.Fatalf("status line mode: %q", a.Mode)
	}
	m.flash = ""
	clickText(t, m, m.h-1, "/effort high")
	if a.Effort != "max" {
		t.Fatalf("status line effort: %q", a.Effort)
	}

	// With two panes, the right pane's footer steps its own agent.
	m.setLayout(2)
	var right *Agent
	for _, p := range m.panes {
		if p != nil && p != a {
			right = p
		}
	}
	m.View()
	clickText(t, m, 1+m.areaH(), "default")
	if right == nil || right.Model != "opus" || a.Model != "sonnet" {
		t.Fatalf("right pane chip: right=%v a=%q", right, a.Model)
	}

	// "+ new" opens the new-agent form.
	clickText(t, m, 1, "+ new")
	if m.overlay != ovNew {
		t.Fatalf("+ new: overlay %d", m.overlay)
	}
}
