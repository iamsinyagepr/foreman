package main

import (
	"os"
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v2"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestSyntaxThemes(t *testing.T) {
	defer func() { activeTheme = 0 }()
	if len(syntaxThemes) != len(themeNames) {
		t.Fatalf("only %d of %d themes loaded", len(syntaxThemes), len(themeNames))
	}
	for _, th := range syntaxThemes[1:] {
		if th.bg == "" {
			t.Errorf("%s has no background", th.name)
		}
	}
	m, e := openTestFile(t, "home.duet", duetPage)
	upskale := tokenStyle(chroma.NameFunction)
	m.onKey(tea.KeyMsg{Type: tea.KeyF12})
	if m.overlay != ovTheme || !strings.Contains(ansi.Strip(m.View()), "Dracula") {
		t.Fatal("F12 should open the theme picker")
	}
	m.onKey(tea.KeyMsg{Type: tea.KeyDown}) // Dracula
	if curTheme().name != "dracula" || tokenStyle(chroma.NameFunction) == upskale {
		t.Fatalf("moving should preview: %s", curTheme().name)
	}
	m.onKey(tea.KeyMsg{Type: tea.KeyEsc})
	if curTheme().name != "upskale" {
		t.Fatal("esc should go back to the theme before")
	}
	m.command("/theme nord")
	if curTheme().name != "nord" || e.hlVer != -1 {
		t.Fatalf("/theme nord: %s (hlVer %d)", curTheme().name, e.hlVer)
	}
	m.save()
	activeTheme = 0
	newModel(config{startDir: m.cfg.startDir})
	if curTheme().name != "nord" {
		t.Fatalf("theme not restored: %s", curTheme().name)
	}
	if out := m.View(); !strings.Contains(out, "Page") {
		t.Fatal("editor didn't render under a theme")
	}
	_ = os.Getenv
}
