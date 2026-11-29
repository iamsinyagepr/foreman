package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Formatting a file (alt+f): the language server's formatter when it has
// one (gopls, duet lsp, …), else a formatter installed on this computer that
// reads stdin (gofmt, prettier, ruff, black, rustfmt), else the built-in one
// for JSON. The result replaces the text as one undo step.

type formatDoneMsg struct {
	path string
	ver  int // the edit the text was formatted from: a later edit wins
	text string
	tool string
	err  error
}

type lspFormatMsg struct {
	path  string
	id    int
	edits []textEdit
}

type textEdit struct {
	startLine, startChar, endLine, endChar int
	text                                   string
}

// formatterFor is a stdin-to-stdout formatter for path, if one is installed.
func formatterFor(path, root string) []string {
	local := func(name string) string {
		for _, n := range []string{name + ".cmd", name} {
			if p := filepath.Join(root, "node_modules", ".bin", n); fileExists(p) {
				return p
			}
		}
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
		return ""
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		if p, err := exec.LookPath("gofmt"); err == nil {
			return []string{p}
		}
	case ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".json", ".css", ".scss", ".less", ".html", ".vue", ".md", ".yaml", ".yml", ".graphql":
		if p := local("prettier"); p != "" {
			return []string{p, "--stdin-filepath", path}
		}
	case ".py":
		if p, err := exec.LookPath("ruff"); err == nil {
			return []string{p, "format", "--stdin-filename", path, "-"}
		}
		if p, err := exec.LookPath("black"); err == nil {
			return []string{p, "-q", "-"}
		}
	case ".rs":
		if p, err := exec.LookPath("rustfmt"); err == nil {
			return []string{p, "--emit", "stdout"}
		}
	}
	return nil
}

func (m *model) formatFile(t *Agent) tea.Cmd {
	e := t.Edit
	if c := e.lsp; c != nil && c.dead == "" && c.canFormat {
		m.syncLSP(e)
		e.formatReq = c.format(e.Path, e.indent)
		e.message = "formatting…"
		return nil
	}
	text, ver, path := e.Text(), e.ver, e.Path
	if cmdline := formatterFor(path, t.Cwd); cmdline != nil {
		e.message = "formatting with " + filepath.Base(cmdline[0]) + "…"
		dir := t.Cwd
		return func() tea.Msg {
			out, err := runFormatter(cmdline, dir, text)
			return formatDoneMsg{path: path, ver: ver, text: out, tool: filepath.Base(cmdline[0]), err: err}
		}
	}
	if strings.EqualFold(filepath.Ext(path), ".json") {
		var buf bytes.Buffer
		if err := json.Indent(&buf, []byte(text), "", e.indent); err != nil {
			e.message = "not valid JSON: " + err.Error()
			return nil
		}
		e.ReplaceText(strings.TrimRight(buf.String(), "\n")+"\n", "built-in JSON formatter")
		return nil
	}
	if e.lsp == nil && e.noServer != "" {
		e.message = "no formatter for " + e.lang + ": install its language server or formatter"
	} else {
		e.message = "no formatter for " + e.lang
	}
	return nil
}

func runFormatter(cmdline []string, dir, text string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cmdline[0], cmdline[1:]...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(text)
	hideWindow(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		if i := strings.IndexByte(msg, '\n'); i > 0 {
			msg = msg[:i]
		}
		return "", fmt.Errorf("%s", msg)
	}
	return strings.ReplaceAll(out.String(), "\r\n", "\n"), nil
}

// ReplaceText swaps in formatted text, keeping the cursor on its line.
func (e *Editor) ReplaceText(text, tool string) {
	text = strings.TrimSuffix(text, "\n")
	if text == strings.TrimSuffix(e.Text(), "\n") {
		e.message = "already formatted (" + tool + ")"
		return
	}
	hadNewline := len(e.lines) > 1 && len(e.lines[len(e.lines)-1]) == 0
	e.checkpoint("format")
	var lines [][]rune
	for _, l := range strings.Split(text, "\n") {
		lines = append(lines, []rune(l))
	}
	if hadNewline {
		lines = append(lines, []rune{})
	}
	e.lines = lines
	e.folds, e.prevN = nil, 0
	e.row = min(e.row, len(e.lines)-1)
	e.col = min(e.col, len(e.lines[e.row]))
	e.want = e.visCol()
	e.changed()
	e.message = "formatted with " + tool
}

// applyEdits applies LSP text edits (positions as rune offsets per line).
func applyEdits(text string, edits []textEdit) string {
	lines := strings.Split(text, "\n")
	offset := func(line, char int) int {
		if line >= len(lines) {
			return len([]rune(text))
		}
		o := 0
		for i := 0; i < line; i++ {
			o += len([]rune(lines[i])) + 1
		}
		return o + min(char, len([]rune(lines[line])))
	}
	type span struct {
		from, to int
		text     string
	}
	var spans []span
	for _, ed := range edits {
		spans = append(spans, span{offset(ed.startLine, ed.startChar), offset(ed.endLine, ed.endChar), ed.text})
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].from > spans[j].from })
	rs := []rune(text)
	for _, s := range spans {
		if s.from > s.to || s.to > len(rs) {
			continue
		}
		rs = append(rs[:s.from], append([]rune(strings.ReplaceAll(s.text, "\r\n", "\n")), rs[s.to:]...)...)
	}
	return string(rs)
}

func (m *model) onFormatted(path string, apply func(*Editor)) {
	for _, t := range m.tabs {
		if t.isFile() && strings.EqualFold(t.Edit.Path, path) {
			apply(t.Edit)
			m.syncLSP(t.Edit)
		}
	}
}
