package main

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Screen, top to bottom: header (1) · tabs (1) · transcript card + sidebar
// cards · input card (2 + input) · key hints (1).

const sidebarW = 34

func (m *model) showSidebar() bool {
	return m.sidebar && (m.w >= 96 && m.layoutN <= 2 || m.w >= 170)
}

// areaH is the outer height of the transcript card and the sidebar column.
func (m *model) areaH() int { return max(5, m.h-3-m.bottomH()) }

func (m *model) mainW() int {
	if m.showSidebar() {
		return m.w - sidebarW - 1
	}
	return m.w
}

func (m *model) layout() {
	m.input.SetWidth(m.w - 4)
	for _, t := range m.tabs {
		t.dirty = true
	}
}

// ---- cards ---------------------------------------------------------------

// card draws a box w cells wide and h tall (h <= 0: fit the body) with the
// title set into the top border and an optional note in the bottom one.
func card(title, foot, body string, w, h int, border lipgloss.Color) string {
	b := lipgloss.NewStyle().Foreground(border)
	inner := max(1, w-4)
	var top string
	if title != "" {
		head := b.Render("┌─") + " " + ansi.Truncate(title, max(1, w-6), "…") + " "
		top = head + b.Render(strings.Repeat("─", max(0, w-1-lipgloss.Width(head)))+"┐")
	} else {
		top = b.Render("┌" + strings.Repeat("─", w-2) + "┐")
	}
	bottom := b.Render("└" + strings.Repeat("─", w-2) + "┘")
	if foot != "" {
		f := " " + ansi.Truncate(foot, max(1, w-8), "…") + " "
		bottom = b.Render("└"+strings.Repeat("─", max(0, w-3-lipgloss.Width(f)))) + f + b.Render("─┘")
	}
	lines := strings.Split(body, "\n")
	if h > 0 {
		n := h - 2
		if len(lines) > n {
			lines = lines[:n]
		}
		for len(lines) < n {
			lines = append(lines, "")
		}
	}
	var out strings.Builder
	out.WriteString(top + "\n")
	side := b.Render("│")
	for _, ln := range lines {
		ln = ansi.Truncate(ln, inner, "…")
		out.WriteString(side + " " + ln + strings.Repeat(" ", max(0, inner-lipgloss.Width(ln))) + " " + side + "\n")
	}
	out.WriteString(bottom)
	return out.String()
}

func colored(c lipgloss.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }

// ---- whole screen --------------------------------------------------------

func (m *model) View() string {
	if m.w == 0 {
		return ""
	}
	m.zones = m.zones[:0]
	a := m.cur()
	var area string
	switch m.overlay {
	case ovNone:
		area = m.panesView()
		if m.showSidebar() {
			area = lipgloss.JoinHorizontal(lipgloss.Top, area, " ", m.sidebarView())
		}
	default:
		var box string
		switch m.overlay {
		case ovNew:
			box = m.formView()
		case ovUsage:
			box = m.usageView()
		case ovBoard:
			box = m.boardView()
		case ovHelp:
			box = helpView(m.w, m.areaH())
		case ovModel:
			box = m.modelView()
		case ovFiles:
			box = m.finderView()
		case ovTheme:
			box = m.themeView()
		case ovKeys:
			box = m.paletteView()
		}
		area = lipgloss.Place(m.w, m.areaH(), lipgloss.Center, lipgloss.Center, box)
	}
	area = lipgloss.NewStyle().Height(m.areaH()).MaxHeight(m.areaH()).Render(area)

	head := colored(a.color()).Bold(true).Render(fmt.Sprintf("%s message %d %s", gYou, m.active+1, a.Name)) + "  "
	title := head + modelChip(a) + " " + phaseChips(a)
	offering := !a.isFile() && len(a.Asks) == 0 && len(a.offer) > 0
	picking := !a.isFile() && len(a.Asks) == 0 && !offering && a.pick() != nil
	if !a.isFile() && len(a.Asks) == 0 && !picking && !offering {
		// The card's top border is "┌─ " then the title.
		m.chipZones(a, 2+m.areaH(), 3+lipgloss.Width(head), m.w-3)
	}
	foot := sDim.Render("enter send · ctrl+j new line · tap ctrl for shortcuts")
	if a.running() {
		foot = sWarn.Render("busy — enter queues · esc stops")
	}
	input := card(title, foot, m.input.View(), m.w, m.input.Height()+2, a.color())
	if a.isFile() {
		input = m.fileInputCard(a)
	} else if a.question() != nil {
		input = m.questionCard(a)
		m.questionZones(a, 2+m.areaH())
	} else if len(a.Asks) > 0 {
		input = m.permCard(a)
	} else if offering {
		input = m.offerCard(a)
		m.offerZones(a, 2+m.areaH())
	} else if picking {
		input = m.pickCard(a)
		m.pickZones(a, 2+m.areaH())
	}
	return strings.Join([]string{m.headerView(), m.tabBar(), area, input, m.statusLine()}, "\n")
}

func shortPath(p string, w int) string {
	if lipgloss.Width(p) <= w {
		return p
	}
	return "…" + ansi.TruncateLeft(p, lipgloss.Width(p)-w+1, "")
}

// ---- header, tabs, hints -------------------------------------------------

func (m *model) headerView() string {
	left := sAccent.Bold(true).Render(" " + gLogo + " " + appTitle())
	m.upd.btnX0, m.upd.btnX1 = 0, 0
	if b := m.updateButton(); b != "" {
		m.upd.btnX0 = lipgloss.Width(left) + 2
		m.upd.btnX1 = m.upd.btnX0 + lipgloss.Width(b)
		left += "  " + b
	}
	var parts []string
	running := 0
	for _, t := range m.tabs {
		if t.running() {
			running++
		}
	}
	if running > 0 {
		parts = append(parts, sWarn.Bold(true).Render(fmt.Sprintf("%s %d running", spinner[m.spin%len(spinner)], running)))
	}
	sleeping := 0
	for _, t := range m.tabs {
		if t.sleeping() {
			sleeping++
		}
	}
	if sleeping > 0 {
		parts = append(parts, sWarn.Render(fmt.Sprintf("%s %d sleeping", gSleep, sleeping)))
	}
	for _, k := range []string{"five_hour", "seven_day"} {
		w, ok := m.limits[k]
		if !ok {
			parts = append(parts, sDim.Render(limitLabel(k)+" –"))
			continue
		}
		p := sDim.Render(limitLabel(k)+" ") + limitStyle(w.Utilization).Bold(true).Render(fmtPct(w.Utilization))
		if !m.showSidebar() {
			p += sDim.Render(" " + resetShort(w.ResetsAt))
		}
		parts = append(parts, p)
	}
	right := strings.Join(parts, sDim.Render("  │  ")) + " "
	gap := max(1, m.w-lipgloss.Width(left)-lipgloss.Width(right))
	return left + strings.Repeat(" ", gap) + right
}

// resetShort is "resets in 2h14m" within a day, otherwise "resets Sat 12:00".
func resetShort(unix int64) string {
	if unix <= 0 {
		return ""
	}
	t := time.Unix(unix, 0)
	if d := time.Until(t); d < 24*time.Hour {
		return "resets in " + fmtDur(max(0, d))
	}
	return "resets " + t.Format("Mon 15:04")
}

// tabUse is how much of the current 5-hour and weekly windows agent a used.
func (m *model) tabUse(a *Agent) (p5, p7 float64) {
	now := time.Now()
	s5 := windowStart(m.limits, "five_hour", 5*time.Hour, now)
	s7 := windowStart(m.limits, "seven_day", 7*24*time.Hour, now)
	for _, e := range m.ledger {
		if e.TabID != a.ID {
			continue
		}
		if !e.At.Before(s5) {
			p5 += e.Usage.Pct5h
		}
		if !e.At.Before(s7) {
			p7 += e.Usage.Pct7d
		}
	}
	return p5, p7
}

func limitLabel(k string) string {
	switch k {
	case "five_hour":
		return "5h"
	case "seven_day":
		return "week"
	}
	return strings.ReplaceAll(k, "_", " ")
}

func limitStyle(u float64) lipgloss.Style {
	switch {
	case u >= 0.8:
		return sErr.Bold(true)
	case u >= 0.5:
		return sWarn
	}
	return sAccent
}

func (m *model) tabIcon(t *Agent) string {
	switch {
	case t.isFile() && t.Edit.dirty:
		return "*"
	case t.isFile():
		return "≡"
	case len(t.Asks) > 0 || t.pick() != nil || len(t.offer) > 0:
		return gAsk
	case t.running():
		return spinner[m.spin%len(spinner)]
	case t.sleeping():
		return gSleep
	case t.Status == stError:
		return gFail
	case t.Unread:
		return gUnread
	case t.Stage == len(stages)-1:
		return gDone
	}
	return gIdle
}

func (m *model) tabBar() string {
	labels := make([]string, len(m.tabs))
	for i, t := range m.tabs {
		l := fmt.Sprintf("%d %s %s", i+1, m.tabIcon(t), ansi.Truncate(t.Name, 18, "…"))
		if d, n := planProgress(t.Plan); n > 0 {
			l += fmt.Sprintf(" %d/%d", d, n)
		}
		var st lipgloss.Style
		if i == m.active {
			st = sTabOn.Background(t.color())
			l = gActive + " " + l
		} else {
			st = sTabOff.Foreground(t.color())
			if t.Status == stError {
				st = st.Foreground(cDanger)
			}
			if t.Unread {
				st = st.Bold(true)
			}
		}
		labels[i] = st.Render(l)
	}
	plus := sTabNew.Render("+ new  ctrl+n")
	lo, hi := m.active, m.active+1
	width := lipgloss.Width(labels[m.active]) + lipgloss.Width(plus) + 4
	for {
		grew := false
		if hi < len(labels) && width+lipgloss.Width(labels[hi])+1 <= m.w {
			width += lipgloss.Width(labels[hi]) + 1
			hi++
			grew = true
		}
		if lo > 0 && width+lipgloss.Width(labels[lo-1])+1 <= m.w {
			lo--
			width += lipgloss.Width(labels[lo]) + 1
			grew = true
		}
		if !grew {
			break
		}
	}
	// Each tab and "+ new" can be clicked. The bar is " " + [‹ ] + tabs + [ ›] + " " + plus.
	x := 1
	if lo > 0 {
		x += lipgloss.Width("‹ ")
	}
	for i := lo; i < hi; i++ {
		i, w := i, lipgloss.Width(labels[i])
		m.zone(1, x, w, m.w, func() tea.Cmd { m.switchTo(i); return m.tick() })
		x += w + 1
	}
	x-- // no space after the last tab
	if hi < len(labels) {
		x += lipgloss.Width(" ›")
	}
	m.zone(1, x+1, lipgloss.Width(plus), m.w, func() tea.Cmd { return m.openForm() })
	out := strings.Join(labels[lo:hi], " ")
	if lo > 0 {
		out = sDim.Render("‹ ") + out
	}
	if hi < len(labels) {
		out += sDim.Render(" ›")
	}
	return " " + out + " " + plus
}

func keyHint(k, what string) string { return sKey.Render(k) + sDim.Render(" "+what) }

func (m *model) statusLine() string {
	if m.flash != "" && time.Since(m.flashAt) < 4*time.Second {
		return m.flashStyle.Render(" " + ansi.Truncate(m.flash, m.w-2, "…"))
	}
	// One way in to every shortcut, plus the few that matter right now.
	hints := []string{keyHint("ctrl", "all shortcuts")}
	a := m.cur()
	switch {
	case a.isFile():
		hints = append(hints, keyHint("ctrl+s", "save"), keyHint("alt+f", "format"))
	case len(a.offer) > 0:
		hints = append(hints, keyHint("p", "parallel workers"), keyHint("enter", "all here"), keyHint("esc", "not now"))
	case a.pick() != nil:
		hints = append(hints, keyHint("1 2", "keep one version"), keyHint("b", "both"))
	case a.running():
		hints = append(hints, keyHint("esc", "stop"), keyHint("enter", "queue a message"))
	case a.planReady && a.Parent == "":
		hints = append(hints, keyHint("enter", "implement"), keyHint("/parallel", "run steps side by side"))
	case a.reviewReady:
		hints = append(hints, keyHint("enter", "check the merged change"))
	case a.sleeping():
		hints = append(hints, keyHint("esc", "cancel sleep"), keyHint("/wake", "continue now"), keyHint("enter", "queue a message"))
	default:
		hints = append(hints, keyHint("enter", "send"))
	}
	if m.layoutN > 1 {
		hints = append(hints, keyHint("ctrl+l", "next pane"))
	}
	// The model, mode and effort are always on the right: the key that
	// steps each one, its command, and what it is set to now. The hints
	// give way first when narrow.
	right := ""
	var rightParts []string
	if !a.isFile() {
		rightParts = []string{
			keyHint("alt+m", "/model "+modelName(a.Model)),
			keyHint("shift+tab", "/mode "+orDefault(a.Mode, "default")),
			keyHint("alt+e", "/effort "+a.turnEffort()),
		}
		right = strings.Join(rightParts, "   ") + " "
	}
	left := ansi.Truncate(" "+strings.Join(hints, "   "), max(0, m.w-lipgloss.Width(right)-2), "…")
	if right == "" {
		return left
	}
	// Each of the three can be clicked to step it, like its key.
	x := lipgloss.Width(left) + max(1, m.w-lipgloss.Width(left)-lipgloss.Width(right))
	acts := []func(){func() { m.cycleModel(a) }, func() { m.cycleMode(a) }, func() { m.setEffort(a, "") }}
	for i, p := range rightParts {
		act := acts[i]
		m.zone(m.h-1, x, lipgloss.Width(p), m.w, func() tea.Cmd { act(); return m.tick() })
		x += lipgloss.Width(p) + 3
	}
	return left + strings.Repeat(" ", max(1, m.w-lipgloss.Width(left)-lipgloss.Width(right))) + right
}

// ---- transcript ----------------------------------------------------------

func wrap(s string, w int) []string {
	if w < 10 {
		w = 10
	}
	return strings.Split(lipgloss.NewStyle().Width(w).Render(s), "\n")
}

func renderTranscript(lines []Line, w int, color lipgloss.Color) string {
	you := colored(color).Bold(true)
	var b strings.Builder
	for i, l := range lines {
		pre := ""
		if l.Sub {
			pre = sSub.Render("│ ")
		}
		pw := lipgloss.Width(pre)
		switch l.Kind {
		case "you":
			if i > 0 {
				b.WriteString("\n")
			}
			for j, ln := range wrap(l.Text, w-4) {
				mark := "  "
				if j == 0 {
					mark = you.Render(gYou + " ")
				}
				b.WriteString(mark + sYouMsg.Render(" "+ln+strings.Repeat(" ", max(0, w-4-lipgloss.Width(ln)))+" ") + "\n")
			}
			b.WriteString("\n")
		case "ai":
			for j, ln := range renderMarkdown(l.Text, w-2-pw) {
				mark := "  "
				if j == 0 {
					mark = sClaude.Bold(true).Render(gAI + " ")
				}
				b.WriteString(pre + mark + ln + "\n")
			}
		case "tool":
			name, sum, _ := strings.Cut(l.Text, "\x00")
			head := pre + "  " + sTool.Render(gTool+" "+name) + "  "
			b.WriteString(head + sDim.Render(ansi.Truncate(sum, max(5, w-lipgloss.Width(head)), "…")) + "\n")
		case "res":
			text := strings.TrimSpace(l.Text)
			rows := strings.Split(text, "\n")
			first := strings.TrimSpace(rows[0])
			if first == "" {
				first = "(no output)"
			}
			if len(rows) > 1 {
				first += fmt.Sprintf("  (+%d lines)", len(rows)-1)
			}
			st := sDim
			if l.Err {
				st = sErr
			}
			head := pre + "    " + gResult + " "
			b.WriteString(sDim.Render(head) + st.Render(ansi.Truncate(first, max(5, w-lipgloss.Width(head)), "…")) + "\n")
		case "info":
			b.WriteString(sDim.Italic(true).Render("  "+l.Text) + "\n")
		case "err":
			for j, ln := range wrap(l.Text, w-4) {
				mark := "    "
				if j == 0 {
					mark = "  " + gFail + " "
				}
				b.WriteString(sErr.Render(mark+ln) + "\n")
			}
		case "done":
			label := sGood.Render(" "+gDone+" done ") + sDim.Render("· "+l.Text+" ")
			b.WriteString(sRule.Render("  ──") + label + sRule.Render(strings.Repeat("─", max(0, w-4-lipgloss.Width(label)))) + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// ---- sidebar -------------------------------------------------------------

func (m *model) sidebarView() string {
	a := m.cur()
	if a.isFile() {
		return m.fileSidebar(a)
	}
	inner := sidebarW - 4
	ac := colored(a.color())

	// Agent card: stage, status, settings.
	boxes := ""
	for i := range stages {
		if i <= a.Stage {
			boxes += ac.Render("●")
		} else {
			boxes += sDim.Render("○")
		}
	}
	agent := []string{sLabel.Render("stage  ") + ac.Bold(true).Render(stages[a.Stage]) + "  " + boxes}
	switch {
	case a.running():
		el := ""
		if !a.TurnStart.IsZero() {
			el = fmtDur(time.Since(a.TurnStart))
		}
		agent = append(agent, sLabel.Render("status ")+sWarn.Bold(true).Render(spinner[m.spin%len(spinner)]+" running ")+sDim.Render(el))
		act := wrap(a.Activity, inner)
		for _, ln := range act[:min(2, len(act))] {
			agent = append(agent, sText.Render(ln))
		}
	case a.sleeping():
		agent = append(agent, sLabel.Render("status ")+sWarn.Bold(true).Render(gSleep+" sleeping ")+sDim.Render(a.SleepWhy))
		agent = append(agent, sText.Render(sleepLabel(a.SleepUntil)))
	case a.Status == stError:
		agent = append(agent, sLabel.Render("status ")+sErr.Bold(true).Render(gFail+" error"))
	default:
		agent = append(agent, sLabel.Render("status ")+sDim.Render(gIdle+" idle"))
	}
	if n := len(a.Queue); n > 0 {
		agent = append(agent, sWarn.Render(fmt.Sprintf("%d message(s) queued", n)))
	}
	if p, w := m.workerParent(a); p != nil {
		agent = append(agent, sLabel.Render("worker ")+sText.Render(fmt.Sprintf("%d of %d for %s", w.N, len(p.Split.Workers), p.Name)))
	}
	agent = append(agent, sLabel.Render("model  ")+sText.Render(modelName(a.Model)),
		sLabel.Render("perms  ")+colored(modeColor(a.Mode)).Bold(true).Render(orDefault(a.Mode, "default")))
	agentCard := card(ac.Bold(true).Render(fmt.Sprintf("%s %d %s", gActive, m.active+1, a.Name)), sDim.Render("ctrl+s stage"), strings.Join(agent, "\n"), sidebarW, 0, a.color())

	// Limits card.
	var lim []string
	for _, k := range []string{"five_hour", "seven_day"} {
		w, ok := m.limits[k]
		if !ok {
			lim = append(lim, sLabel.Render(fmt.Sprintf("%-5s", limitLabel(k)))+sDim.Render("no reading yet"))
			continue
		}
		lim = append(lim, sLabel.Render(fmt.Sprintf("%-5s", limitLabel(k)))+pctBar(w.Utilization, inner-10)+" "+limitStyle(w.Utilization).Bold(true).Render(fmt.Sprintf("%4s", fmtPct(w.Utilization))),
			sDim.Render("     "+resetShort(w.ResetsAt)))
	}
	p5, p7 := m.tabUse(a)
	lim = append(lim, sLabel.Render("tab  ")+sText.Render("5h "+fmtPct(p5)+" · week "+fmtPct(p7)),
		sLabel.Render("ctx  ")+sText.Render(fmtTok(a.Context))+sDim.Render(fmt.Sprintf(" · %d turns", a.Usage.Turns)))
	limCard := card(sStrong.Render("Limits"), sDim.Render("ctrl+u"), strings.Join(lim, "\n"), sidebarW, 0, cSteel)

	used := lipgloss.Height(agentCard) + lipgloss.Height(limCard)
	parts := []string{agentCard, limCard}
	if a.Split != nil {
		wc := m.workersCard(a, inner)
		used += lipgloss.Height(wc)
		parts = append(parts, wc)
	}
	planH := m.areaH() - used
	if planH >= 4 {
		var plan []string
		title := sStrong.Render("Plan")
		if d, n := planProgress(a.Plan); n > 0 {
			title += sDim.Render(fmt.Sprintf(" %d/%d", d, n))
			plan = append(plan, progressBar(d, n, inner, a.color()), "")
			for _, it := range a.Plan {
				switch it.State {
				case planDone:
					plan = append(plan, sGood.Render(gDone+" ")+sDim.Render(it.Text))
				case planActive:
					plan = append(plan, sWarn.Bold(true).Render(gCurrent+" ")+sStrong.Render(it.Text))
				default:
					plan = append(plan, sDim.Render(gPending+" ")+sText.Render(it.Text))
				}
			}
		} else {
			plan = append(plan, sDim.Render("No plan yet. Agents post a"), sDim.Render("checklist for multi-step work."))
		}
		parts = append(parts, card(title, "", strings.Join(plan, "\n"), sidebarW, planH, cSteel))
	}
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func progressBar(done, total, w int, c lipgloss.Color) string {
	if total == 0 || w <= 0 {
		return ""
	}
	fill := done * w / total
	return colored(c).Render(strings.Repeat("█", fill)) + sDim.Render(strings.Repeat("░", w-fill))
}

func pctBar(f float64, w int) string {
	w = max(1, w)
	n := max(0, min(w, int(f*float64(w)+0.5)))
	return limitStyle(f).Render(strings.Repeat("█", n)) + sDim.Render(strings.Repeat("░", w-n))
}

// ---- overlays ------------------------------------------------------------

func overlayCard(title, foot string, rows []string, w, maxH int) string {
	if len(rows) > maxH-2 && maxH > 3 {
		rows = append(rows[:maxH-3], sDim.Render("…"))
	}
	return card(sAccent.Bold(true).Render(title), sDim.Render(foot), strings.Join(rows, "\n"), w, 0, cAccent)
}

func (m *model) formView() string {
	labels := []string{"Name", "Directory", "Model", "First task"}
	rows := []string{""}
	for i, l := range labels {
		lab := sLabel.Render(fmt.Sprintf("%-13s", "  "+l))
		if m.formFoc == i {
			lab = sAccent.Bold(true).Render(fmt.Sprintf("%-13s", gActive+" "+l))
		}
		rows = append(rows, lab+m.form[i].View(), "")
	}
	lab := sLabel.Render(fmt.Sprintf("%-13s", "  Permissions"))
	mode := sText.Render("◄ " + permModes[m.formMode] + " ►")
	if m.formFoc == fMode {
		lab = sAccent.Bold(true).Render(fmt.Sprintf("%-13s", gActive+" Permissions"))
		mode = sAccent.Bold(true).Render("◄ " + permModes[m.formMode] + " ►")
	}
	rows = append(rows, lab+mode, "")
	if m.formErr != "" {
		rows = append(rows, sErr.Render(gFail+" "+m.formErr), "")
	}
	rows = append(rows, sDim.Render("Agents run headless and can't ask for approval:"),
		sDim.Render("tools the permission mode doesn't allow are denied"),
		sDim.Render("and reported in the transcript."))
	return overlayCard("New agent", "tab move · ←→ permissions · enter create · esc cancel", rows, min(m.w-4, 76), m.areaH())
}

func (m *model) usageView() string {
	r := buildReport(m.ledger, m.limits, time.Now())
	var rows []string
	rows = append(rows, "", sStrong.Render("Plan limits"))
	if len(m.limits) == 0 {
		rows = append(rows, sDim.Render("No reading yet: limits show after the first turn finishes."))
	}
	keys := make([]string, 0, len(m.limits))
	for k := range m.limits {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		w := m.limits[k]
		name := map[string]string{"five_hour": "5-hour", "seven_day": "Weekly"}[k]
		if name == "" {
			name = limitLabel(k)
		}
		rows = append(rows, sLabel.Render(fmt.Sprintf("%-8s ", name))+pctBar(w.Utilization, 30)+" "+limitStyle(w.Utilization).Bold(true).Render(fmt.Sprintf("%4s", fmtPct(w.Utilization)))+"  "+sDim.Render(resetShort(w.ResetsAt)))
	}

	rows = append(rows, "", sStrong.Render("Used from these tabs"))
	row := func(name string, pct float64, of string, turns int) string {
		return sLabel.Render(fmt.Sprintf("%-20s", name)) + sStrong.Render(fmt.Sprintf("%5s", fmtPct(pct))) + sDim.Render(fmt.Sprintf("  of the %s limit · %d turns", of, turns))
	}
	rows = append(rows, row("This 5-hour window", r.Window5h.Pct5h, "5-hour", r.Window5h.Turns),
		row("This week", r.Week.Pct7d, "weekly", r.Week.Turns),
		row("Today", r.Today.Pct7d, "weekly", r.Today.Turns))

	if len(r.ByAgent) > 0 {
		rows = append(rows, "", sStrong.Render("By agent")+sDim.Render("  this week, % of weekly"))
		colors := map[string]lipgloss.Color{}
		for _, t := range m.tabs {
			colors[t.Name] = t.color()
		}
		peak := max(r.ByAgent[0].Pct, 0.0001)
		for _, x := range r.ByAgent[:min(6, len(r.ByAgent))] {
			c, ok := colors[x.Key]
			if !ok {
				c = cSteel
			}
			n := max(1, int(x.Pct/peak*24))
			rows = append(rows, colored(c).Bold(true).Render(fmt.Sprintf("%-18s ", ansi.Truncate(x.Key, 18, "…")))+colored(c).Render(strings.Repeat("█", n))+
				" "+sStrong.Render(fmtPct(x.Pct))+sDim.Render(fmt.Sprintf("  %d turns", x.Turns)))
		}
	}

	peak := 0.0001
	for _, d := range r.Days {
		peak = max(peak, d.Pct)
	}
	shades := []string{"░", "▒", "▓", "█"}
	heat := ""
	for _, d := range r.Days {
		if d.Pct <= 0 {
			heat += sRule.Render("··")
			continue
		}
		heat += sAccent.Render(strings.Repeat(shades[min(3, int(d.Pct/peak*3.99))], 2))
	}
	rows = append(rows, "", sStrong.Render("Last 14 days")+sDim.Render("  darker = more of the weekly limit (peak "+fmtPct(peak)+")"),
		heat, sDim.Render(fmt.Sprintf("%-14s%14s", r.Days[0].Key, r.Days[len(r.Days)-1].Key)))

	if len(r.ByDir) > 0 {
		rows = append(rows, "", sStrong.Render("By directory")+sDim.Render("  30 days, % of weekly"))
		for _, x := range r.ByDir[:min(4, len(r.ByDir))] {
			rows = append(rows, sText.Render(fmt.Sprintf("%-44s", shortPath(x.Key, 44)))+sStrong.Render(fmt.Sprintf("%5s", fmtPct(x.Pct))))
		}
	}
	rows = append(rows, "", sDim.Render("Bars are your whole plan, shared with all Claude use. Per-tab"),
		sDim.Render("figures are the rise seen across each turn run here."))
	return overlayCard("Usage", "esc close", rows, min(m.w-4, 78), m.areaH())
}

func (m *model) boardView() string {
	rows := []string{"", sLabel.Render(fmt.Sprintf("  %-2s %-18s %-9s %-9s %-6s %9s  %s", "#", "agent", "stage", "status", "plan", "5h/week", "now"))}
	cw := min(m.w-4, 112)
	actW := max(10, cw-75)
	for i, t := range m.tabs {
		status := "idle"
		switch {
		case t.isFile() && t.Edit.dirty:
			status = "modified"
		case t.isFile():
			status = "file"
		case t.running():
			status = "running"
		case t.sleeping():
			status = "sleeping"
		case t.Status == stError:
			status = "error"
		}
		plan := "—"
		if d, n := planProgress(t.Plan); n > 0 {
			plan = fmt.Sprintf("%d/%d", d, n)
		}
		now := t.Activity
		if t.sleeping() {
			now = t.SleepWhy + " · " + sleepLabel(t.SleepUntil)
		}
		if now == "" && len(t.Queue) > 0 {
			now = fmt.Sprintf("%d queued", len(t.Queue))
		}
		p5, p7 := m.tabUse(t)
		line := fmt.Sprintf("%s %-2d %-18s %-9s %-9s %-6s %9s  %s", m.tabIcon(t), i+1, ansi.Truncate(t.Name, 18, "…"), stages[t.Stage], status, plan, fmtPct(p5)+"/"+fmtPct(p7), ansi.Truncate(now, actW, "…"))
		if i == m.boardSel {
			line = sSelRow.Background(t.color()).Render(line + strings.Repeat(" ", max(0, cw-4-lipgloss.Width(line))))
		} else {
			line = colored(t.color()).Render(line)
		}
		rows = append(rows, line)
	}
	return overlayCard("Board", "↑↓ select · enter open · s next stage · esc close", rows, cw, m.areaH())
}

func helpView(w, h int) string {
	keys := [][2]string{
		{"enter", "send (queued if busy)"},
		{"ctrl+j", "newline"},
		{"esc", "stop the running turn"},
		{"ctrl+n", "new agent tab"},
		{"ctrl+w", "close tab"},
		{"tab", "next pane (one pane: next tab)"},
		{"ctrl+t ctrl+r", "next / previous tab in this pane"},
		{"alt+1…9", "jump to tab"},
		{"ctrl+g", "1 → 2 → 3 → 4 panes"},
		{"ctrl+e", "pick the model"},
		{"alt+m", "next model: default → opus → sonnet → haiku"},
		{"alt+e", "next effort: low → medium → high → max"},
		{"ctrl+f", "open a file to edit"},
		{"in a file", "alt+f format · ctrl+b fold · F9 fold all"},
		{"F12", "editor theme"},
		{"ctrl+l", "next pane (also in a file)"},
		{"shift+tab", "cycle permission mode"},
		{"y a n", "permission card: once, always, deny"},
		{"1 2 b e", "pick card: one version, both, both to edit"},
		{"/parallel [n]", "run the plan's steps in parallel workers"},
		{"/merge", "merge the workers now"},
		{"ctrl+s", "advance the stage"},
		{"ctrl+o", "board of every agent"},
		{"ctrl+u", "usage and limits"},
		{"ctrl+p", "toggle sidebar"},
		{"pgup pgdn", "scroll (ctrl+b: back to bottom)"},
		{"mouse", "click a pane to focus, wheel to scroll"},
		{"click", "a tab, + new, or a model/mode/effort chip"},
		{"drag", "select text: copied when you let go"},
		{"ctrl+c", "quit (state is saved)"},
	}
	cmds := [][2]string{
		{"/name <text>", "rename tab"},
		{"/cd <dir>", "change directory (new session)"},
		{"/model [name]", "picker, or opus · sonnet · haiku · id"},
		{"/split <1-4>", "number of panes"},
		{"/open [path]", "edit a file (blank: finder)"},
		{"/mode <mode>", strings.Join(permModes, " · ")},
		{"/effort [level]", strings.Join(efforts, " · ") + " (no level: next one)"},
		{"/stage <name>", strings.Join(stages, " · ")},
		{"/new", "fresh Claude session"},
		{"/clear", "clear the transcript view"},
		{"/plan clear", "forget the tracked plan"},
		{"/wake", "continue a tab sleeping on the limits now"},
		{"/usage /board", "open those views"},
		{"other /…", "passed to Claude"},
	}
	col := func(title string, items [][2]string, kw int, key bool) []string {
		rows := []string{sStrong.Render(title), ""}
		for _, k := range items {
			label := sText.Render(fmt.Sprintf("%-*s", kw, k[0]))
			if key {
				label = sKey.Render(k[0]) + strings.Repeat(" ", max(1, kw-lipgloss.Width(k[0])-2))
			}
			rows = append(rows, label+sDim.Render(k[1]))
		}
		return rows
	}
	left, right := col("Keys", keys, 13, true), col("Commands", cmds, 15, false)
	if w >= 120 {
		side := lipgloss.JoinHorizontal(lipgloss.Top, strings.Join(left, "\n"), "     ", strings.Join(right, "\n"))
		return overlayCard("Help", "esc close", append([]string{""}, strings.Split(side, "\n")...), min(w-4, 116), h)
	}
	return overlayCard("Help", "esc close", append(append(append([]string{""}, left...), ""), right...), min(w-4, 64), h)
}
