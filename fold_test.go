package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const duetPage = `Page(name: "Home")

Build(
  Column(children: [
    Text(child: "one"),
    Text(child: "two"),
  ])
)
`

func openTestFile(t *testing.T, name, body string) (*model, *Editor) {
	t.Helper()
	os.Setenv("FOREMAN_HOME", t.TempDir())
	dir := t.TempDir()
	p := filepath.Join(dir, name)
	os.WriteFile(p, []byte(body), 0o644)
	m := newModel(config{startDir: dir, fresh: true})
	m.send = func(tea.Msg) {}
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 38})
	if err := m.openFile(p, dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, c := range m.lsps {
			c.close()
		}
		time.Sleep(200 * time.Millisecond)
	})
	return m, m.cur().Edit
}

func TestFolding(t *testing.T) {
	m, e := openTestFile(t, "home.txt", duetPage)
	e.Goto(2, 0) // Build(
	m.onKey(tea.KeyMsg{Type: tea.KeyCtrlB})
	if !e.folds[2] {
		t.Fatal("ctrl+b should fold Build(")
	}
	out := ansi.Strip(m.View())
	if !strings.Contains(out, "Build( … 5 lines )") || strings.Contains(out, `"one"`) {
		t.Fatalf("folded view wrong:\n%s", out)
	}
	if !strings.Contains(out, "3►") {
		t.Error("folded line should show ► in the gutter")
	}
	// Moving down from the folded line skips the hidden block.
	m.onKey(tea.KeyMsg{Type: tea.KeyDown})
	if e.row != 8 {
		t.Fatalf("down from a fold went to line %d", e.row+1)
	}
	m.onKey(tea.KeyMsg{Type: tea.KeyUp})
	if e.row != 2 {
		t.Fatalf("up onto a fold went to line %d", e.row+1)
	}
	// An edit above shifts the fold with its line.
	e.Goto(0, 0)
	m.onKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !e.folds[3] || e.folds[2] {
		t.Fatalf("fold didn't move with the edit: %v", e.folds)
	}
	// Going to a hidden line opens the fold.
	e.Goto(6, 0)
	if len(e.folds) != 0 {
		t.Fatalf("goto into a fold should unfold: %v", e.folds)
	}
	// F9 folds every inner block, F9 again unfolds.
	m.onKey(tea.KeyMsg{Type: tea.KeyF9})
	if !e.folds[4] {
		t.Fatalf("fold all: %v", e.folds)
	}
	m.onKey(tea.KeyMsg{Type: tea.KeyF9})
	if len(e.folds) != 0 {
		t.Fatalf("unfold all: %v", e.folds)
	}
	// Clicking the ▼ beside a line number folds it.
	m.View()
	r := m.paneRects()[m.focus]
	y := -1
	for i, l := range e.shown {
		if l == 3 {
			y = r.y + 1 + i
		}
	}
	m.Update(tea.MouseMsg{X: r.x + 2 + e.digits, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !e.folds[3] {
		t.Fatalf("clicking the gutter marker didn't fold: %v", e.folds)
	}
}

func TestFormatWithGofmt(t *testing.T) {
	m, e := openTestFile(t, "x.go", "package x\nfunc  f( ){\nreturn\n}\n")
	e.lsp = nil // use the formatter, not gopls, so the test doesn't depend on it
	cmd := m.editorKey(m.cur(), tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}, Alt: true})
	if cmd == nil {
		t.Skip("gofmt isn't installed: " + e.message)
	}
	m.Update(cmd())
	if got := e.Text(); got != "package x\n\nfunc f() {\n\treturn\n}\n" {
		t.Fatalf("formatted:\n%q (%s)", got, e.message)
	}
	m.onKey(tea.KeyMsg{Type: tea.KeyCtrlZ})
	if !strings.Contains(e.Text(), "func  f( ){") {
		t.Fatal("formatting should undo in one step")
	}
}

func TestFormatJSONBuiltIn(t *testing.T) {
	m, e := openTestFile(t, "a.json", `{"a":1,"b":[1,2]}`)
	m.editorKey(m.cur(), tea.KeyMsg{Type: tea.KeyF10})
	// The file had no final newline, so the result keeps it that way.
	if e.Text() != "{\n  \"a\": 1,\n  \"b\": [\n    1,\n    2\n  ]\n}" {
		t.Fatalf("%q (%s)", e.Text(), e.message)
	}
}

// Formats a .duet file through the real duet lsp (installed in go/bin).
func TestFormatDuetThroughLanguageServer(t *testing.T) {
	home, _ := os.UserHomeDir()
	duet := filepath.Join(home, "go", "bin", "duet.exe")
	if _, err := os.Stat(duet); err != nil {
		t.Skip("no duet in go/bin")
	}
	os.Setenv("FOREMAN_HOME", t.TempDir())
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "duet.json"), []byte(`{"name":"t"}`), 0o644)
	os.MkdirAll(filepath.Join(dir, "node_modules", ".bin"), 0o755)
	os.WriteFile(filepath.Join(dir, "node_modules", ".bin", "duet.cmd"), []byte("@\""+duet+"\" %*\r\n"), 0o644)
	page := filepath.Join(dir, "home.duet")
	os.WriteFile(page, []byte("Page(name:\"Home\")\nBuild(Column(children:[Text(child:\"hi\")]))\n"), 0o644)

	msgs := make(chan tea.Msg, 64)
	m := newModel(config{startDir: dir, fresh: true})
	m.send = func(x tea.Msg) { msgs <- x }
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 38})
	if err := m.openFile(page, dir); err != nil {
		t.Fatal(err)
	}
	e := m.cur().Edit
	defer e.lsp.close()
	deadline := time.After(15 * time.Second)
	for !e.lsp.ready {
		select {
		case x := <-msgs:
			m.Update(x)
		case <-deadline:
			t.Fatal("duet lsp never answered")
		}
	}
	if !e.lsp.canFormat {
		t.Fatal("duet lsp should offer formatting")
	}
	before := e.Text()
	m.editorKey(m.cur(), tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}, Alt: true})
	for e.formatReq != 0 {
		select {
		case x := <-msgs:
			m.Update(x)
		case <-deadline:
			t.Fatal("no formatting answer")
		}
	}
	if e.Text() == before || !strings.Contains(e.message, "formatted with duet") {
		t.Fatalf("not formatted (%s):\n%s", e.message, e.Text())
	}
	t.Logf("duet fmt:\n%s", e.Text())
}
