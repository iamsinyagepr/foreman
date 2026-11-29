package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Select and copy. The app takes the mouse (for clicks, the wheel and
// folding), which stops the terminal selecting text itself, so it selects
// for you: drag across an agent's transcript or a file and the text is
// copied to the clipboard when you let go. A click without a drag clears it;
// dragging past the top or bottom of a pane scrolls it.

// textSel is the selection being made or just made. In a transcript a
// point is (rendered line, display column); in a file it's (row, rune col).
type textSel struct {
	pane        *Agent
	file        bool
	aLine, aCol int // where the drag started
	hLine, hCol int // where it is now
	dragging    bool
	moved       bool
}

var sSel = lipgloss.NewStyle().Foreground(cInk).Background(cAccent)

// ordered returns the selection's start and end, start first.
func (s *textSel) ordered() (l0, c0, l1, c1 int) {
	if s.hLine < s.aLine || s.hLine == s.aLine && s.hCol < s.aCol {
		return s.hLine, s.hCol, s.aLine, s.aCol
	}
	return s.aLine, s.aCol, s.hLine, s.hCol
}

// paneRect finds where the selection's pane is on screen now.
func (m *model) paneRect(a *Agent) (rect, bool) {
	rs := m.paneRects()
	for j, p := range m.panes {
		if p == a && j < len(rs) {
			return rs[j], true
		}
	}
	return rect{}, false
}

// selPoint maps a screen cell inside (or beside) pane r to a selection point.
func (m *model) selPoint(a *Agent, r rect, x, y int) (line, col int) {
	h := r.h - 2
	i := max(0, min(h-1, y-r.y-1))
	if a.isFile() {
		e := a.Edit
		if len(e.shown) == 0 {
			return 0, 0
		}
		row := e.shown[min(i, len(e.shown)-1)]
		saved := e.row
		e.row = row
		col = e.colFromVis(max(0, e.left+x-r.x-2-e.gutter))
		e.row = saved
		return row, col
	}
	return a.top(h) + i, max(0, x-r.x-2)
}

// onSelectMouse handles a left-button press, drag or release. It reports
// whether it used the event.
func (m *model) onSelectMouse(msg tea.MouseMsg) bool {
	switch {
	case msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft:
		m.sel = nil
		j := m.paneAt(msg.X, msg.Y)
		if j < 0 || m.panes[j] == nil {
			return false
		}
		p, r := m.panes[j], m.paneRects()[j]
		if msg.Y <= r.y || msg.Y >= r.y+r.h-1 {
			return false // the border: just focus
		}
		if !p.isFile() && len(p.cacheLines) == 0 {
			return false
		}
		l, c := m.selPoint(p, r, msg.X, msg.Y)
		m.sel = &textSel{pane: p, file: p.isFile(), aLine: l, aCol: c, hLine: l, hCol: c, dragging: true}
		return false // the click itself still focuses and places the cursor
	case msg.Action == tea.MouseActionMotion && m.sel != nil && m.sel.dragging:
		s := m.sel
		r, ok := m.paneRect(s.pane)
		if !ok {
			m.sel = nil
			return true
		}
		// Past the edge: scroll a line and keep selecting.
		switch {
		case msg.Y <= r.y && s.file:
			s.pane.Edit.Scroll(-1)
		case msg.Y <= r.y:
			m.scroll(s.pane, -1)
		case msg.Y >= r.y+r.h-1 && s.file:
			s.pane.Edit.Scroll(1)
		case msg.Y >= r.y+r.h-1:
			m.scroll(s.pane, 1)
		}
		if s.file {
			s.pane.Edit.Render(r.w-4, r.h-2, true, s.pane.color()) // refresh which lines are shown
		}
		s.hLine, s.hCol = m.selPoint(s.pane, r, msg.X, msg.Y)
		s.moved = s.moved || s.hLine != s.aLine || s.hCol != s.aCol
		if s.file {
			e := s.pane.Edit
			e.Goto(s.hLine, 0)
			e.col = min(s.hCol, len(e.lines[e.row]))
			e.want = e.visCol()
		}
		return true
	case msg.Action == tea.MouseActionRelease && m.sel != nil && m.sel.dragging:
		s := m.sel
		s.dragging = false
		if !s.moved {
			m.sel = nil
			return true
		}
		text := m.selText()
		if text == "" {
			m.sel = nil
			return true
		}
		if err := copyText(text); err != nil {
			m.note("couldn't copy: " + err.Error())
			return true
		}
		n := strings.Count(text, "\n") + 1
		what := fmt.Sprintf("%d characters", len([]rune(text)))
		if n > 1 {
			what = fmt.Sprintf("%d lines", n)
		}
		m.flash, m.flashStyle, m.flashAt = "copied "+what+" · click to clear", sGood, time.Now()
		return true
	}
	return false
}

// selText is the selected text, as plain text.
func (m *model) selText() string {
	s := m.sel
	if s == nil {
		return ""
	}
	l0, c0, l1, c1 := s.ordered()
	if s.file {
		e := s.pane.Edit
		if l0 >= len(e.lines) {
			return ""
		}
		l1 = min(l1, len(e.lines)-1)
		var b strings.Builder
		for r := l0; r <= l1; r++ {
			line := e.lines[r]
			from, to := 0, len(line)
			if r == l0 {
				from = min(c0, len(line))
			}
			if r == l1 {
				to = min(c1, len(line))
			}
			if from < to {
				b.WriteString(string(line[from:to]))
			}
			if r < l1 {
				if e.crlf {
					b.WriteString("\r")
				}
				b.WriteString("\n")
			}
		}
		return b.String()
	}
	lines := s.pane.cacheLines
	if l0 >= len(lines) {
		return ""
	}
	l1 = min(l1, len(lines)-1)
	var out []string
	for l := l0; l <= l1; l++ {
		plain := ansi.Strip(lines[l])
		from, to := 0, lipgloss.Width(plain)
		if l == l0 {
			from = c0
		}
		if l == l1 {
			to = c1
		}
		out = append(out, strings.TrimRight(ansi.Cut(plain, from, to), " "))
	}
	return strings.Join(out, "\n")
}

// highlight paints display columns [c0, c1) of a rendered line as selected.
func highlight(line string, c0, c1 int) string {
	if c1 <= c0 {
		return line
	}
	if w := lipgloss.Width(line); w < c1 {
		line += strings.Repeat(" ", c1-w)
	}
	return ansi.Truncate(line, c0, "") + "\x1b[0m" + sSel.Render(ansi.Strip(ansi.Cut(line, c0, c1))) + ansi.TruncateLeft(line, c1, "")
}

// selectTranscript highlights the selection in a transcript pane's lines,
// where body[i] is rendered line start+i.
func (m *model) selectTranscript(a *Agent, body []string, start, w int) {
	s := m.sel
	if s == nil || s.pane != a || s.file {
		return
	}
	l0, c0, l1, c1 := s.ordered()
	for i := range body {
		l := start + i
		if l < l0 || l > l1 {
			continue
		}
		from, to := 0, w
		if l == l0 {
			from = c0
		}
		if l == l1 {
			to = c1
		}
		body[i] = highlight(body[i], min(from, w), min(to, w))
	}
}

// selectFile highlights the selection in a file pane's rendered lines.
func (m *model) selectFile(a *Agent, body []string, w int) {
	s := m.sel
	if s == nil || s.pane != a || !s.file {
		return
	}
	e := a.Edit
	l0, c0, l1, c1 := s.ordered()
	for i := range body {
		if i >= len(e.shown) {
			break
		}
		row := e.shown[i]
		if row < l0 || row > l1 || row >= len(e.lines) {
			continue
		}
		line := e.lines[row]
		from, to := 0, visOf(line, len(line))+1 // +1 shows the line break
		if row == l0 {
			from = visOf(line, min(c0, len(line)))
		}
		if row == l1 {
			to = visOf(line, min(c1, len(line)))
		}
		x0 := max(e.gutter, min(w, e.gutter+from-e.left))
		x1 := max(e.gutter, min(w, e.gutter+to-e.left))
		body[i] = highlight(body[i], x0, x1)
	}
}

// copyText puts text on the clipboard (a variable so tests can catch it).
var copyText = clipboard.WriteAll
