package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func drag(m *model, x0, y0, x1, y1 int) {
	m.Update(tea.MouseMsg{X: x0, Y: y0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m.Update(tea.MouseMsg{X: x1, Y: y1, Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion})
	m.Update(tea.MouseMsg{X: x1, Y: y1, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
}

// findCell is where text first appears on screen.
func findCell(t *testing.T, m *model, text string) (int, int) {
	t.Helper()
	for y, l := range strings.Split(ansi.Strip(m.View()), "\n") {
		if i := strings.Index(l, text); i >= 0 {
			return ansi.StringWidth(l[:i]), y
		}
	}
	t.Fatalf("%q not on screen", text)
	return 0, 0
}

func TestSelectAndCopy(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	var got string
	copyText = func(s string) error { got = s; return nil }
	dir := t.TempDir()
	m := newModel(config{startDir: dir, fresh: true})
	m.send = func(tea.Msg) {}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 32})
	a := m.cur()
	a.add(Line{Kind: "ai", Text: "alpha bravo charlie\ndelta echo foxtrot"})
	m.View()

	// Within one line: from "bravo" to the end of "charlie".
	x, y := findCell(t, m, "bravo")
	drag(m, x, y, x+len("bravo charlie"), y)
	if got != "bravo charlie" {
		t.Fatalf("one line: %q", got)
	}
	// Across lines.
	x2, y2 := findCell(t, m, "echo")
	drag(m, x, y, x2+len("echo"), y2)
	if !strings.HasPrefix(got, "bravo charlie") || !strings.HasSuffix(got, "delta echo") || strings.Count(got, "\n") != 1 {
		t.Fatalf("two lines: %q", got)
	}
	// A plain click copies nothing and clears the selection.
	got = ""
	drag(m, x, y, x, y)
	if got != "" || m.sel != nil {
		t.Fatalf("click copied %q", got)
	}

	// In a file the copy is the file's own text.
	p := filepath.Join(dir, "a.txt")
	os.WriteFile(p, []byte("first line\nsecond line\n"), 0o644)
	if err := m.openFile(p, dir); err != nil {
		t.Fatal(err)
	}
	m.View()
	fx, fy := findCell(t, m, "first line")
	fx += len("first ")
	sx, sy := findCell(t, m, "second")
	drag(m, fx, fy, sx+len("second"), sy)
	if got != "line\nsecond" {
		t.Fatalf("file: %q", got)
	}
}
