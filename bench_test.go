package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func benchModel(t testing.TB, withFile bool) *model {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	dir := t.TempDir()
	m := newModel(config{startDir: dir, fresh: true})
	m.send = func(tea.Msg) {}
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 45})
	a := m.cur()
	for i := 0; i < 200; i++ {
		a.add(Line{Kind: "you", Text: "please change the header"})
		a.add(Line{Kind: "ai", Text: "## Plan\nThe **parser** is in `events.go`:\n- one thing\n- another `thing`\n```go\nfunc x() {}\n```"})
		a.add(Line{Kind: "tool", Text: "Read\x00C:/some/long/path/file.go"})
		a.add(Line{Kind: "res", Text: "ok\nmore"})
	}
	if withFile {
		var b strings.Builder
		for i := 0; i < 2000; i++ {
			b.WriteString("    Text(child: \"line ${state.n}\", size: FontSize.md, weight: FontWeight.bold),\n")
		}
		p := filepath.Join(dir, "big.duet")
		os.WriteFile(p, []byte(b.String()), 0o644)
		m.openFile(p, dir)
		for _, c := range m.lsps {
			c.close()
		}
		m.cur().Edit.lsp = nil
		time.Sleep(300 * time.Millisecond)
	}
	return m
}

func TestRenderCost(t *testing.T) {
	for _, file := range []bool{false, true} {
		m := benchModel(t, file)
		m.View()
		start := time.Now()
		n, size := 30, 0
		for i := 0; i < n; i++ {
			if file {
				m.cur().Edit.Scroll(3)
			} else {
				m.scroll(m.cur(), -3)
			}
			size = len(m.View())
		}
		ms := float64(time.Since(start).Microseconds()) / float64(n) / 1000
		t.Logf("file=%v: %.1f ms per frame, %d KB written per frame", file, ms, size/1024)
		// Scrolling redraws every frame: anything slow here (a PATH search,
		// matching every lexer) makes the wheel feel laggy. It was 72 ms.
		if ms > 20 {
			t.Errorf("a frame takes %.1f ms; scrolling needs it well under 20", ms)
		}
	}
}
