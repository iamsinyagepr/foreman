package main

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Clickable spots: the tabs and "+ new" in the tab bar, and the model, mode
// and effort chips (on the message box, each pane's footer and the status
// line). Whatever draws one records where it went while the screen is drawn,
// and a left click is checked against those spots before anything else.
//
//	tab          shows that tab        + new     opens the new-agent form
//	model chip   next model (alt+m)    mode chip next permission mode (shift+tab)
//	effort chip  next effort (alt+e)

type clickZone struct {
	y, x0, x1 int
	act       func() tea.Cmd
}

// zone records a clickable spot w cells wide at (x, y), cut off at limit.
func (m *model) zone(y, x, w, limit int, act func() tea.Cmd) {
	x1 := min(x+w, limit)
	if w <= 0 || x >= x1 {
		return
	}
	m.zones = append(m.zones, clickZone{y: y, x0: x, x1: x1, act: act})
}

// clickZoneAt runs the spot under (x, y), if there is one.
func (m *model) clickZoneAt(x, y int) (tea.Cmd, bool) {
	for _, z := range m.zones {
		if y == z.y && x >= z.x0 && x < z.x1 {
			return z.act(), true
		}
	}
	return nil, false
}

// chipZones records the model, mode and effort chips drawn as
// modelChip + " " + modeChip + " " + effortChip, starting at x.
func (m *model) chipZones(a *Agent, y, x, limit int) {
	steps := []struct {
		w   int
		act func()
	}{
		{lipgloss.Width(modelChip(a)), func() { m.cycleModel(a) }},
		{lipgloss.Width(modeChip(a.turnMode())), func() { m.cycleMode(a) }},
		{lipgloss.Width(effortChip(a.turnEffort())), func() { m.setEffort(a, "") }},
	}
	for _, s := range steps {
		act := s.act
		m.zone(y, x, s.w, limit, func() tea.Cmd { act(); return m.tick() })
		x += s.w + 1
	}
}
