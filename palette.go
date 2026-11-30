package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// The Shortcuts modal: every key for what has focus, opened by tapping Ctrl
// on its own (or F1). Type to filter, scroll with ↑↓ / PgUp / PgDn / the
// wheel, enter to run one, or just press the shortcut itself.

type shortcut struct {
	group, key, label string
	insert            string // a /command: put this in the message box instead
}

// ctrlTapMsg fires a moment after a lone Ctrl press; if no other key came
// in between, the Ctrl was meant on its own.
type ctrlTapMsg struct{ seq int }

// A tap is a Ctrl press with nothing after it for longer than Windows' key
// repeat delay (500 ms by default), so holding Ctrl never counts as one.
const (
	ctrlTapWait   = 600 * time.Millisecond
	ctrlRepeatGap = 250 * time.Millisecond
)

func (m *model) shortcuts() []shortcut {
	var out []shortcut
	add := func(group string, items ...[2]string) {
		for _, it := range items {
			out = append(out, shortcut{group: group, key: it[0], label: it[1]})
		}
	}
	a := m.cur()
	if a.isFile() {
		add("This file",
			[2]string{"ctrl+s", "save"},
			[2]string{"ctrl+z", "undo"},
			[2]string{"ctrl+y", "redo"},
			[2]string{"alt+f", "format the file"},
			[2]string{"ctrl+b", "fold or unfold the block here"},
			[2]string{"f9", "fold every block / unfold all"},
			[2]string{"ctrl+@", "complete the word (ctrl+space)"},
			[2]string{"ctrl+k", "cut the line"},
			[2]string{"ctrl+d", "duplicate the line"},
			[2]string{"tab", "indent"},
			[2]string{"shift+tab", "outdent"},
			[2]string{"f12", "editor theme"},
		)
	} else {
		add("This agent",
			[2]string{"enter", "send the message (queued while busy)"},
			[2]string{"ctrl+j", "new line in the message"},
			[2]string{"esc", "stop the running turn"},
			[2]string{"ctrl+e", "pick the model"},
			[2]string{"alt+m", "next model (default, opus, sonnet, haiku)"},
			[2]string{"shift+tab", "cycle permissions"},
			[2]string{"y a n · 1-9 o", "permission card: once, always, deny · question card: pick, or o to type"},
			[2]string{"1 2 b e", "pick card: keep one worker's version, both, or both with markers"},
			[2]string{"p", "parallel card: run the parts in parallel workers (enter: all in this tab)"},
			[2]string{"alt+e", "next effort (low, medium, high, max)"},
			[2]string{"ctrl+s", "next stage"},
			[2]string{"pgup", "scroll up"},
			[2]string{"pgdown", "scroll down"},
			[2]string{"ctrl+b", "back to the newest message"},
			[2]string{"/update", "install a new version (the header shows when there is one)"},
			[2]string{"drag", "select text: it is copied when you let go"},
		)
	}
	add("Tabs and panes",
		[2]string{"ctrl+n", "new agent"},
		[2]string{"ctrl+f", "open a file"},
		[2]string{"ctrl+w", "close this tab"},
		[2]string{"ctrl+g", fmt.Sprintf("number of panes (now %d)", m.layoutN)},
		[2]string{"ctrl+l", "next pane"},
		[2]string{"ctrl+t", "show the next tab in this pane"},
		[2]string{"ctrl+r", "show the previous tab in this pane"},
		[2]string{"ctrl+p", "show or hide the sidebar"},
	)
	for i, t := range m.tabs {
		if i < 9 {
			add("Tabs and panes", [2]string{fmt.Sprintf("alt+%d", i+1), "go to " + t.Name})
		}
	}
	add("Views",
		[2]string{"ctrl+o", "board of every agent"},
		[2]string{"ctrl+u", "usage and plan limits"},
		[2]string{"f12", "editor theme"},
		[2]string{"ctrl+c", "quit (state is saved)"},
	)
	for _, c := range [][2]string{
		{"/name ", "rename this tab"},
		{"/cd ", "change directory (new session)"},
		{"/model ", "set the model by name"},
		{"/mode ", "set permissions: " + strings.Join(permModes, ", ")},
		{"/effort ", "set the effort: " + strings.Join(efforts, ", ")},
		{"/stage ", "set the stage: " + strings.Join(stages, ", ")},
		{"/split ", "number of panes, 1–4"},
		{"/open ", "open a file by path"},
		{"/theme ", "editor theme by name"},
		{"/new", "fresh Claude session in this tab (starts by planning)"},
		{"/plan", "plan again: plan mode, read-only"},
		{"/parallel ", "run the plan's independent steps in parallel workers (up to 4, or the number given)"},
		{"/parallel cancel", "drop this tab's workers without merging"},
		{"/parallel off", "stop offering parallel workers for multi-part tasks (/parallel on brings it back)"},
		{"/merge", "merge the workers now, stopping those still going"},
		{"/clear", "clear the transcript view"},
		{"/plan clear", "forget the tracked plan"},
		{"/wake", "continue a tab sleeping on the limits now"},
	} {
		out = append(out, shortcut{group: "Commands (typed in an agent's message box)", key: strings.TrimSpace(c[0]), label: c[1], insert: c[0]})
	}
	return out
}

func (m *model) openPalette() tea.Cmd {
	q := textinput.New()
	q.Prompt = gYou + " "
	q.Placeholder = "type to filter · or press the shortcut you want"
	q.CharLimit = 0
	q.Width = 50
	m.palQuery, m.palSel = q, 0
	m.overlay = ovKeys
	m.filterPalette()
	return m.palQuery.Focus()
}

func (m *model) filterPalette() {
	q := strings.ToLower(strings.TrimSpace(m.palQuery.Value()))
	m.palItems = m.palItems[:0]
	for _, s := range m.shortcuts() {
		if q == "" || strings.Contains(strings.ToLower(s.key+" "+s.label+" "+s.group), q) {
			m.palItems = append(m.palItems, s)
		}
	}
	m.palSel = max(0, min(m.palSel, len(m.palItems)-1))
}

func (m *model) onPaletteKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := k.String()
	switch s {
	case "esc":
		m.overlay = ovNone
		return m, nil
	case "up":
		m.palSel = max(0, m.palSel-1)
		return m, nil
	case "down":
		m.palSel = min(len(m.palItems)-1, m.palSel+1)
		return m, nil
	case "pgup":
		m.palSel = max(0, m.palSel-10)
		return m, nil
	case "pgdown":
		m.palSel = min(len(m.palItems)-1, m.palSel+10)
		return m, nil
	case "enter":
		if m.palSel >= 0 && m.palSel < len(m.palItems) {
			return m.runShortcut(m.palItems[m.palSel])
		}
		return m, nil
	}
	// Pressing a listed shortcut runs it. Typing letters filters.
	if k.Type != tea.KeyRunes || k.Alt {
		for _, sc := range m.shortcuts() {
			if sc.insert == "" && sc.key == s {
				return m.runShortcut(sc)
			}
		}
	}
	var cmd tea.Cmd
	m.palQuery, cmd = m.palQuery.Update(k)
	m.palSel = 0
	m.filterPalette()
	return m, cmd
}

func (m *model) runShortcut(sc shortcut) (tea.Model, tea.Cmd) {
	m.overlay = ovNone
	if sc.insert != "" {
		if m.cur().isFile() {
			m.note("commands are typed in an agent's message box: switch to an agent tab, then type " + sc.key)
			return m, m.tick()
		}
		m.input.SetValue(sc.insert)
		m.input.CursorEnd()
		return m, nil
	}
	return m.onKey(keyMsgFor(sc.key))
}

// keyMsgFor turns a key name ("ctrl+g", "f9", "alt+2", "shift+tab") back
// into the key press it names.
func keyMsgFor(s string) tea.KeyMsg {
	switch s {
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "shift+tab":
		return tea.KeyMsg{Type: tea.KeyShiftTab}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "pgup":
		return tea.KeyMsg{Type: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyMsg{Type: tea.KeyPgDown}
	case "ctrl+@":
		return tea.KeyMsg{Type: tea.KeyCtrlAt}
	}
	if rest, ok := strings.CutPrefix(s, "ctrl+"); ok && len(rest) == 1 && rest[0] >= 'a' && rest[0] <= 'z' {
		return tea.KeyMsg{Type: tea.KeyCtrlA + tea.KeyType(rest[0]-'a')}
	}
	if rest, ok := strings.CutPrefix(s, "alt+"); ok && len(rest) == 1 {
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(rest), Alt: true}
	}
	var n int
	if _, err := fmt.Sscanf(s, "f%d", &n); err == nil && n >= 1 && n <= 12 {
		return tea.KeyMsg{Type: tea.KeyF1 - tea.KeyType(n-1)}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func (m *model) paletteView() string {
	w := min(m.w-4, 84)
	rows := []string{"", m.palQuery.View(), ""}
	// The list scrolls to keep the selection in view.
	h := max(5, m.areaH()-9)
	type line struct {
		text string
		item int // -1 for a group heading
	}
	var lines []line
	group := ""
	for i, it := range m.palItems {
		if it.group != group {
			group = it.group
			if len(lines) > 0 {
				lines = append(lines, line{"", -1})
			}
			lines = append(lines, line{sLabel.Render(strings.ToUpper(group)), -1})
		}
		key := sKey.Render(displayKey(it.key))
		text := " " + key + strings.Repeat(" ", max(1, 14-lipgloss.Width(key))) + sText.Render(it.label)
		if i == m.palSel {
			plain := " " + displayKey(it.key) + strings.Repeat(" ", max(1, 13-len(displayKey(it.key)))) + it.label
			text = sSelRow.Background(cAccent).Render(ansi.Truncate(plain, w-6, "…") + strings.Repeat(" ", max(0, w-6-lipgloss.Width(plain))))
		}
		lines = append(lines, line{text, i})
	}
	at := 0
	for i, l := range lines {
		if l.item == m.palSel {
			at = i
		}
	}
	first := max(0, min(at-h/2, len(lines)-h))
	for i := first; i < min(len(lines), first+h); i++ {
		rows = append(rows, lines[i].text)
	}
	if len(m.palItems) == 0 {
		rows = append(rows, sDim.Render(" nothing matches"))
	}
	more := ""
	if first > 0 || first+h < len(lines) {
		more = fmt.Sprintf(" · %d of %d", m.palSel+1, len(m.palItems))
	}
	return overlayCard("Shortcuts", "↑↓ scroll · enter run · or press the key"+more+" · esc close", rows, w, m.areaH())
}

func displayKey(k string) string {
	switch k {
	case "ctrl+@":
		return "ctrl+space"
	case "pgdown":
		return "pgdn"
	}
	if strings.HasPrefix(k, "f") && len(k) <= 3 {
		return strings.ToUpper(k)
	}
	return k
}
