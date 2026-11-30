package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// The transcript area shows 1–4 panes. Each pane shows one tab; a tab is in
// at most one pane. The focused pane always shows the active tab (m.cur()),
// and the input box sends to it.

const maxPanes = 4

type rect struct{ x, y, w, h int }

func (r rect) has(x, y int) bool { return x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h }

// paneRects lays out n panes in the transcript area. y is relative to the
// top of the screen (the area starts below the header and tab bar).
func (m *model) paneRects() []rect {
	W, H, top := m.mainW(), m.areaH(), 2
	half := func(n int) (int, int) { return n / 2, n - n/2 }
	switch m.layoutN {
	case 2:
		if W >= 100 {
			a, b := half(W)
			return []rect{{0, top, a, H}, {a, top, b, H}}
		}
		a, b := half(H)
		return []rect{{0, top, W, a}, {0, top + a, W, b}}
	case 3:
		if W >= 150 {
			a := W / 3
			return []rect{{0, top, a, H}, {a, top, a, H}, {2 * a, top, W - 2*a, H}}
		}
		a, b := half(W)
		c, d := half(H)
		return []rect{{0, top, a, H}, {a, top, b, c}, {a, top + c, b, d}}
	case 4:
		a, b := half(W)
		c, d := half(H)
		return []rect{{0, top, a, c}, {a, top, b, c}, {0, top + c, a, d}, {a, top + c, b, d}}
	}
	return []rect{{0, top, W, H}}
}

func (m *model) visible(a *Agent) bool {
	for _, p := range m.panes {
		if p == a {
			return true
		}
	}
	return false
}

func (m *model) tabIndex(a *Agent) int {
	for i, t := range m.tabs {
		if t == a {
			return i
		}
	}
	return -1
}

// normalize repairs the pane list after tabs or the layout change: drops
// closed tabs and duplicates, fills empty slots with tabs not on screen, and
// makes sure the active tab sits in the focused pane.
func (m *model) normalize() {
	m.layoutN = max(1, min(maxPanes, m.layoutN))
	seen := map[*Agent]bool{}
	var kept []*Agent
	for _, p := range m.panes {
		if p != nil && m.tabIndex(p) >= 0 && !seen[p] {
			seen[p] = true
			kept = append(kept, p)
		}
	}
	cur := m.cur()
	if !seen[cur] {
		kept = append([]*Agent{cur}, kept...)
		seen[cur] = true
	}
	for _, t := range m.tabs {
		if len(kept) >= m.layoutN {
			break
		}
		if !seen[t] {
			seen[t] = true
			kept = append(kept, t)
		}
	}
	if len(kept) > m.layoutN {
		// Keep the active tab when trimming.
		idx := 0
		for i, p := range kept {
			if p == cur {
				idx = i
			}
		}
		if idx >= m.layoutN {
			kept[m.layoutN-1] = cur
		}
		kept = kept[:m.layoutN]
	}
	for len(kept) < m.layoutN {
		kept = append(kept, nil)
	}
	m.panes = kept
	for i, p := range m.panes {
		if p == cur {
			m.focus = i
		}
	}
}

// show makes tab i active: it focuses the pane already showing it, or puts
// it in the focused pane.
func (m *model) show(i int) {
	if i < 0 || i >= len(m.tabs) {
		return
	}
	t := m.tabs[i]
	if !m.visible(t) {
		m.panes[m.focus] = t
	}
	m.active = i
	t.Unread = false
	m.normalize()
	m.styleInput()
}

func (m *model) focusPane(j int) {
	if j < 0 || j >= len(m.panes) || m.panes[j] == nil {
		return
	}
	m.show(m.tabIndex(m.panes[j]))
}

// stepPane moves focus to the next non-empty pane in direction d.
func (m *model) stepPane(d int) {
	n := len(m.panes)
	for k := 1; k <= n; k++ {
		j := ((m.focus+d*k)%n + n) % n
		if m.panes[j] != nil {
			m.focusPane(j)
			return
		}
	}
}

// cycleTab puts the next (d=1) or previous tab that isn't on screen into
// the focused pane.
func (m *model) cycleTab(d int) {
	n := len(m.tabs)
	for k := 1; k < n; k++ {
		i := ((m.active+d*k)%n + n) % n
		if !m.visible(m.tabs[i]) {
			m.panes[m.focus] = m.tabs[i]
			m.show(i)
			return
		}
	}
}

func (m *model) setLayout(n int) {
	m.layoutN = max(1, min(maxPanes, n))
	m.normalize()
	m.layout()
	m.save()
}

func (m *model) paneAt(x, y int) int {
	for j, r := range m.paneRects() {
		if j < len(m.panes) && r.has(x, y) {
			return j
		}
	}
	return -1
}

// ---- scrolling -----------------------------------------------------------

func (m *model) paneH(a *Agent) int {
	rs := m.paneRects()
	for j, p := range m.panes {
		if p == a && j < len(rs) {
			return max(1, rs[j].h-2)
		}
	}
	return max(1, m.areaH()-2)
}

// top is the first transcript line a pane of height h shows.
func (a *Agent) top(h int) int {
	n := len(a.cacheLines)
	if a.follow {
		return max(0, n-h)
	}
	return max(0, min(a.yoff, n-h))
}

func (m *model) scroll(a *Agent, delta int) {
	h := m.paneH(a)
	a.yoff = max(0, a.top(h)+delta)
	a.follow = a.yoff >= len(a.cacheLines)-h
}

// ---- rendering -----------------------------------------------------------

func (m *model) panesView() string {
	rs := m.paneRects()
	views := make([]string, len(rs))
	for j, r := range rs {
		views[j] = m.paneCard(j, r)
	}
	W := m.mainW()
	switch m.layoutN {
	case 2:
		if W >= 100 {
			return lipgloss.JoinHorizontal(lipgloss.Top, views...)
		}
		return lipgloss.JoinVertical(lipgloss.Left, views...)
	case 3:
		if W >= 150 {
			return lipgloss.JoinHorizontal(lipgloss.Top, views...)
		}
		return lipgloss.JoinHorizontal(lipgloss.Top, views[0], lipgloss.JoinVertical(lipgloss.Left, views[1], views[2]))
	case 4:
		return lipgloss.JoinVertical(lipgloss.Left,
			lipgloss.JoinHorizontal(lipgloss.Top, views[0], views[1]),
			lipgloss.JoinHorizontal(lipgloss.Top, views[2], views[3]))
	}
	return views[0]
}

func (m *model) paneCard(j int, r rect) string {
	var a *Agent
	if j < len(m.panes) {
		a = m.panes[j]
	}
	if a == nil {
		body := lipgloss.Place(r.w-4, r.h-2, lipgloss.Center, lipgloss.Center, lipgloss.JoinVertical(lipgloss.Center,
			sDim.Render("empty pane"), "", keyHint("ctrl+n", "new agent"), keyHint("ctrl+t", "show a tab here")))
		return card(sDim.Render(fmt.Sprintf("pane %d", j+1)), "", body, r.w, r.h, cHairline)
	}
	if a.isFile() {
		return m.filePane(a, j, r)
	}
	focused := j == m.focus
	inner, h := r.w-4, r.h-2

	if a.dirty || a.cacheW != inner {
		a.cacheLines = strings.Split(renderTranscript(a.Lines, inner, a.color()), "\n")
		a.cacheW, a.dirty = inner, false
	}
	var body string
	if len(a.Lines) == 0 {
		body = lipgloss.Place(inner, h, lipgloss.Center, lipgloss.Center, lipgloss.JoinVertical(lipgloss.Center,
			colored(a.color()).Bold(true).Render(a.Name), sDim.Render(shortPath(a.Cwd, inner)), "",
			sText.Render("Type a task below and press enter.")))
	} else {
		start := a.top(h)
		shown := append([]string(nil), a.cacheLines[start:min(len(a.cacheLines), start+h)]...)
		m.selectTranscript(a, shown, start, inner)
		body = strings.Join(shown, "\n")
	}

	idx := m.tabIndex(a) + 1
	var title string
	border := cSteel
	if focused {
		border = a.color()
		title = colored(a.color()).Bold(true).Render(fmt.Sprintf("%s %d %s", gActive, idx, a.Name))
	} else {
		title = colored(a.color()).Render(fmt.Sprintf("%d %s", idx, a.Name))
		if a.Unread {
			title += sGood.Render(" " + gUnread)
		}
	}
	if m.layoutN == 1 || r.w >= 70 {
		title += sDim.Render("  " + shortPath(a.Cwd, max(10, r.w-lipgloss.Width(title)-10)))
	}

	var foot string
	switch {
	case a.question() != nil:
		foot = sAccent.Bold(true).Render("? waiting for your answer") + sDim.Render("  "+ansi.Truncate(a.question().q().Question, max(5, r.w/2), "…"))
	case len(a.Asks) > 0:
		foot = sWarn.Bold(true).Render(gAsk+" waiting for permission") + sDim.Render("  "+ansi.Truncate(a.Asks[0].Tool, max(5, r.w/2), "…"))
	case len(a.offer) > 0:
		foot = sWarn.Bold(true).Render(fmt.Sprintf("⇉ %d parts could run in parallel", len(a.offer)))
	case a.pick() != nil:
		foot = sWarn.Bold(true).Render(fmt.Sprintf("%s %d section(s) to pick", gAsk, countPicks(a.Split.merge)))
	case a.busy != "":
		foot = sWarn.Render(spinner[m.spin%len(spinner)] + " " + a.busy)
	case a.Split != nil && !a.running():
		foot = sWarn.Render(spinner[m.spin%len(spinner)] + fmt.Sprintf(" waiting for %d of %d workers", a.Split.pending(), len(a.Split.Workers)))
	case a.running():
		el := ""
		if !a.TurnStart.IsZero() {
			el = " " + fmtDur(time.Since(a.TurnStart))
		}
		foot = sWarn.Render(spinner[m.spin%len(spinner)]+" working"+el) + sDim.Render("  "+ansi.Truncate(a.Activity, max(5, r.w/2), "…"))
	case a.Status == stError:
		foot = sErr.Render(gFail + " error")
	case !a.follow:
		foot = sDim.Render("↑ scrolled · pgdn or ctrl+b to follow")
	default:
		foot = modelChip(a) + " " + phaseChips(a)
		// card() draws the foot as "└" + rule + " " + foot + " ─┘".
		fw := lipgloss.Width(ansi.Truncate(foot, max(1, r.w-8), "…")) + 2
		m.chipZones(a, r.y+r.h-1, r.x+1+max(0, r.w-3-fw)+1, r.x+r.w-3)
	}
	return card(title, foot, body, r.w, r.h, border)
}

// ---- model & mode --------------------------------------------------------

type modelChoice struct{ id, label string }

// The CLI accepts these aliases and full ids for --model.
var modelChoices = []modelChoice{
	{"", "Default — from your Claude Code settings"},
	{"opus", "Opus — latest, most capable"},
	{"sonnet", "Sonnet — latest, fast and capable"},
	{"haiku", "Haiku — latest, fastest and lightest"},
	{"claude-fable-5-2", "Fable 5.2"},
	{"claude-opus-5-5", "Opus 5.5"},
	{"claude-sonnet-5-5", "Sonnet 5.5"},
	{"claude-haiku-5-5", "Haiku 5.5"},
}

func modelName(id string) string {
	if id == "" {
		return "default model"
	}
	return id
}

func modelChip(a *Agent) string {
	return lipgloss.NewStyle().Foreground(cText).Background(cHairline).Padding(0, 1).Render(modelName(a.Model))
}

func modeColor(mode string) lipgloss.Color {
	switch mode {
	case "acceptEdits":
		return cViolet
	case "plan":
		return cAccent
	case "bypassPermissions":
		return cDanger
	}
	return cSteel
}

// implementPrompt is what enter on its own sends once a plan is ready.
const implementPrompt = "The plan is approved. Implement it now, step by step, keeping the checklist up to date."

func effortChip(e string) string {
	bg := cHairline
	fg := cText
	if e == "max" {
		bg, fg = cAmber, cInk
	}
	return lipgloss.NewStyle().Foreground(fg).Background(bg).Bold(e == "max").Padding(0, 1).Render(e + " effort")
}

// setEffort sets the tab's effort; "" steps to the next level.
func (m *model) setEffort(a *Agent, e string) bool {
	if e == "" {
		i := 0
		for j, x := range efforts {
			if x == a.turnEffort() {
				i = j
			}
		}
		e = efforts[(i+1)%len(efforts)]
	}
	if !contains(efforts, e) {
		m.note("effort: " + strings.Join(efforts, ", "))
		return false
	}
	a.Effort = e
	note := "effort → " + e + " (planning and implementing)"
	if a.running() {
		note += " · from the next turn"
	}
	m.flash, m.flashStyle, m.flashAt = note, sWarn.Bold(true), time.Now()
	m.save()
	return true
}

// quickModels are what alt+m steps through; ctrl+e picks a pinned version.
var quickModels = []string{"", "opus", "sonnet", "haiku"}

// cycleModel steps the tab to the next of quickModels.
func (m *model) cycleModel(a *Agent) {
	i := -1
	for j, id := range quickModels {
		if id == a.Model {
			i = j
		}
	}
	a.Model = quickModels[(i+1)%len(quickModels)]
	note := "model → " + modelName(a.Model) + " · ctrl+e for a pinned version"
	if a.running() {
		note += " · from the next turn"
	}
	m.flash, m.flashStyle, m.flashAt = note, sWarn.Bold(true), time.Now()
	m.save()
}

// phaseChips show what the next turn runs with: plan mode while planning,
// the tab's own mode while implementing, both at the tab's effort.
func phaseChips(a *Agent) string { return modeChip(a.turnMode()) + " " + effortChip(a.turnEffort()) }

func modeChip(mode string) string {
	return lipgloss.NewStyle().Foreground(cInk).Background(modeColor(mode)).Bold(true).Padding(0, 1).Render(orDefault(mode, "default"))
}

func (m *model) setModel(a *Agent, id string) {
	if a.Model == id {
		return
	}
	a.Model = id
	note := "model → " + modelName(id)
	if a.running() {
		note += " (from the next turn)"
	}
	a.add(Line{Kind: "info", Text: note})
	m.save()
}

func (m *model) cycleMode(a *Agent) {
	i := 0
	for j, p := range permModes {
		if p == orDefault(a.Mode, "default") {
			i = j
		}
	}
	a.Mode = permModes[(i+1)%len(permModes)]
	note := "permissions → " + a.Mode + modeHelp(a.Mode)
	if a.Phase != phaseBuild {
		note = "implementing will use " + a.Mode + modeHelp(a.Mode) + " · planning stays read-only"
	}
	m.flash, m.flashStyle, m.flashAt = note, colored(modeColor(a.Mode)).Bold(true), time.Now()
	m.save()
}

func modeHelp(mode string) string {
	switch mode {
	case "acceptEdits":
		return "  (file edits allowed, other tools denied)"
	case "plan":
		return "  (read-only: the agent plans, changes nothing)"
	case "bypassPermissions":
		return "  (every tool allowed, including shell commands)"
	}
	return "  (only tools already allowed in your settings)"
}

func (m *model) modelView() string {
	a := m.cur()
	rows := []string{"", sDim.Render("Applies to " + a.Name + "'s next turn; the conversation carries on."), ""}
	for i, c := range modelChoices {
		mark := "  "
		if c.id == a.Model {
			mark = sGood.Render(gDone + " ")
		}
		line := fmt.Sprintf("%-20s %s", orDefault(c.id, "default"), c.label)
		if i == m.modelSel {
			line = sSelRow.Background(a.color()).Render(" " + line + strings.Repeat(" ", max(0, 62-lipgloss.Width(line))))
		} else {
			line = " " + sText.Render(line)
		}
		rows = append(rows, mark+line)
	}
	rows = append(rows, "", sDim.Render("Any other model id: type /model <id>"))
	return overlayCard("Model for "+a.Name, "↑↓ choose · enter set · esc cancel", rows, min(m.w-4, 72), m.areaH())
}
