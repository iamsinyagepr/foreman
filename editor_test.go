package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func typeAll(m *model, s string) {
	for _, r := range s {
		switch r {
		case '\n':
			m.onKey(tea.KeyMsg{Type: tea.KeyEnter})
		default:
			m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
	}
}

func TestEditorEditingUndoAndSave(t *testing.T) {
	dir := t.TempDir()
	os.Setenv("FOREMAN_HOME", t.TempDir())
	path := filepath.Join(dir, "main.go")
	os.WriteFile(path, []byte("package main\r\n\r\nfunc main() {\r\n}\r\n"), 0o644)

	m := newModel(config{startDir: dir, fresh: true})
	m.send = func(tea.Msg) {}
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 38})
	if err := m.openFile(path, dir); err != nil {
		t.Fatal(err)
	}
	defer func() { // gopls may be running for this file
		for _, c := range m.lsps {
			c.close()
		}
		time.Sleep(500 * time.Millisecond)
	}()
	a := m.cur()
	if !a.isFile() || m.layoutN != 2 || m.panes[1] != a {
		t.Fatalf("file should open beside the agent: layout %d panes %v", m.layoutN, m.panes)
	}
	e := a.Edit
	if !e.crlf || e.indent != "\t" {
		t.Fatalf("crlf %v indent %q", e.crlf, e.indent)
	}
	e.Goto(2, len("func main() {"))
	typeAll(m, "\nx := f(")
	if got := string(e.lines[3]); got != "\tx := f()" {
		t.Fatalf("auto-indent/pairing: %q", got)
	}
	typeAll(m, ")") // steps over the closer
	if got := string(e.lines[3]); got != "\tx := f()" || e.col != len([]rune(got)) {
		t.Fatalf("step over: %q col %d", got, e.col)
	}
	m.onKey(tea.KeyMsg{Type: tea.KeyCtrlZ}) // the typing
	m.onKey(tea.KeyMsg{Type: tea.KeyCtrlZ}) // the newline
	if len(e.lines) != 5 || string(e.lines[2]) != "func main() {" {
		t.Fatalf("undo: %q", e.Text())
	}
	m.onKey(tea.KeyMsg{Type: tea.KeyCtrlY})
	m.onKey(tea.KeyMsg{Type: tea.KeyCtrlY})
	if !strings.Contains(e.Text(), "x := f()") {
		t.Fatalf("redo: %q", e.Text())
	}
	m.onKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "\tx := f()\r\n") || e.dirty {
		t.Fatalf("saved %q dirty %v", b, e.dirty)
	}
	// The pane shows highlighted code with line numbers and the cursor.
	out := ansi.Strip(m.View())
	for _, want := range []string{"≡ 2 main.go", "1   package main", "4       x := f()", "Ln 4", "editing main.go", "Go"} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q", want)
		}
	}
	// Tab is indentation inside a file, not "next pane".
	m.onKey(tea.KeyMsg{Type: tea.KeyTab})
	if m.cur() != a {
		t.Fatal("tab left the file")
	}
	m.onKey(tea.KeyMsg{Type: tea.KeyCtrlL})
	if m.cur() == a {
		t.Fatal("ctrl+l should move to the agent pane")
	}
}

func TestWordCompletionAndSnippets(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.txt")
	os.WriteFile(path, []byte("customerOrder placed\n"), 0o644)
	m := newModel(config{startDir: dir, fresh: true})
	m.send = func(tea.Msg) {}
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 38})
	m.openFile(path, dir)
	e := m.cur().Edit
	e.Goto(1, 0)
	typeAll(m, "cus")
	if e.comp == nil || len(e.comp.items) == 0 || e.comp.items[0].label != "customerOrder" {
		t.Fatalf("completion %+v", e.comp)
	}
	if !strings.Contains(ansi.Strip(m.View()), "customerOrder  in this file") {
		t.Error("popup not drawn")
	}
	m.onKey(tea.KeyMsg{Type: tea.KeyTab})
	if string(e.lines[1]) != "customerOrder" || e.comp != nil {
		t.Fatalf("accept: %q", string(e.lines[1]))
	}
	if s, c := expandSnippet("Text(child: $1)$0"); s != "Text(child: )" || c != 12 {
		t.Fatalf("snippet %q %d", s, c)
	}
}

func TestDuetHighlighting(t *testing.T) {
	src := "// header\nButton(label: \"Hi ${state.n}\", style: ButtonStyle.ghost, size: 12)"
	lines := highlightLines("x.duet", src)
	if len(lines) != 2 {
		t.Fatalf("lines %d", len(lines))
	}
	style := map[string]cst{}
	for _, sp := range lines[1] {
		style[strings.TrimSpace(sp.text)] = sp.style
	}
	checks := map[string]cst{"Button": {fg: cBlue, bold: true}, "label": {fg: cOffset}, "${state.n}": {fg: cClaude, bold: true}, "ButtonStyle": {fg: cAccent}, "12": {fg: cAmber}}
	for tok, want := range checks {
		if got, ok := style[tok]; !ok || got != want {
			t.Errorf("%s: got %+v (%v), want %+v", tok, got, ok, want)
		}
	}
	if lines[0][0].style.fg != cSteel {
		t.Errorf("comment style %+v", lines[0][0].style)
	}
}

// Drives the real `duet lsp` from the duet repo next door, when it's there.
func TestDuetLanguageServer(t *testing.T) {
	duet, _ := filepath.Abs("../duet/duet.exe")
	if _, err := os.Stat(duet); err != nil {
		t.Skip("no ../duet/duet.exe")
	}
	os.Setenv("FOREMAN_HOME", t.TempDir())
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "duet.json"), []byte(`{"name":"t"}`), 0o644)
	os.MkdirAll(filepath.Join(dir, "pages"), 0o755)
	page := filepath.Join(dir, "pages", "home.duet")
	os.WriteFile(page, []byte("Page(name: \"Home\", route: Route(path: \"/\"))\n\nBuild(\n  Column(children: [\n    \n  ])\n)\n"), 0o644)

	msgs := make(chan tea.Msg, 64)
	m := newModel(config{startDir: dir, fresh: true})
	m.send = func(x tea.Msg) { msgs <- x }
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 38})
	// Use the repo's binary as the project's own duet.
	os.MkdirAll(filepath.Join(dir, "node_modules", ".bin"), 0o755)
	os.WriteFile(filepath.Join(dir, "node_modules", ".bin", "duet.cmd"), []byte("@\""+duet+"\" %*\r\n"), 0o644)
	if err := m.openFile(page, dir); err != nil {
		t.Fatal(err)
	}
	e := m.cur().Edit
	if e.lsp == nil {
		t.Fatal("no language server attached")
	}
	defer e.lsp.close()
	pump := func(until func() bool) {
		deadline := time.After(15 * time.Second)
		for !until() {
			select {
			case x := <-msgs:
				m.Update(x)
			case <-deadline:
				t.Fatalf("timed out; lsp dead=%q ready=%v", e.lsp.dead, e.lsp.ready)
			}
		}
	}
	pump(func() bool { return e.lsp.ready })

	e.Goto(4, 4)
	typeAll(m, "Te")
	pump(func() bool { return e.comp != nil && len(e.comp.items) > 0 })
	found := false
	for _, it := range e.comp.items {
		found = found || it.label == "Text"
	}
	if !found {
		t.Fatalf("no Text in %d completions", len(e.comp.items))
	}
	m.onKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.HasPrefix(strings.TrimSpace(string(e.lines[4])), "Text(") {
		t.Fatalf("accepted %q", string(e.lines[4]))
	}

	// An unknown widget comes back as a problem on its line.
	e.Goto(4, 0)
	m.onKey(tea.KeyMsg{Type: tea.KeyCtrlK})
	e.Goto(3, 0)
	m.onKey(tea.KeyMsg{Type: tea.KeyEnd})
	typeAll(m, "\nNotAWidget(),")
	pump(func() bool { return len(e.diags) > 0 })
	if e.diags[0].line != 4 {
		t.Errorf("diagnostic on line %d: %s", e.diags[0].line+1, e.diags[0].msg)
	}
	t.Logf("diagnostic: %d:%d %s", e.diags[0].line+1, e.diags[0].col+1, e.diags[0].msg)
	if os.Getenv("SHOW") != "" {
		t.Log("\n" + ansi.Strip(m.View()))
	}
}

func TestInboxOpensFileAtLine(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "page.duet")
	os.WriteFile(path, []byte("a\nb\nc\nd\n"), 0o644)
	m := newModel(config{startDir: dir, fresh: true})
	m.send = func(tea.Msg) {}
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 38})
	os.WriteFile(inboxPath(), []byte(`{"open":`+strconvQuote(path)+`,"line":3}`), 0o644)
	m.Update(inboxMsg{})
	if !m.cur().isFile() || m.cur().Edit.row != 2 {
		t.Fatalf("inbox: file %v row %d", m.cur().isFile(), m.cur().Edit.row)
	}
	if _, err := os.Stat(inboxPath()); err == nil {
		t.Fatal("inbox request should be consumed")
	}
	for _, c := range m.lsps {
		c.close()
	}
}

func strconvQuote(s string) string { b, _ := json.Marshal(s); return string(b) }
