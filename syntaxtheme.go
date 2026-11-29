package main

import (
	"fmt"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/lipgloss"
)

// Syntax highlighting themes for the code editor. "Upskale" is the app's own
// palette on the terminal's background; the rest are well-known schemes that
// ship with the highlighter, each drawn on its own background.

type syntaxTheme struct {
	name  string        // what /theme and the saved state use
	label string        // what the picker shows
	style *chroma.Style // nil: the Upskale palette
	bg    lipgloss.Color
	line  lipgloss.Color // the cursor's line
}

var themeNames = []struct{ name, label string }{
	{"upskale", "Upskale"},
	{"dracula", "Dracula"},
	{"monokai", "Monokai"},
	{"onedark", "One Dark"},
	{"github-dark", "GitHub Dark"},
	{"nord", "Nord"},
	{"tokyonight-night", "Tokyo Night"},
	{"catppuccin-mocha", "Catppuccin Mocha"},
	{"gruvbox", "Gruvbox"},
	{"solarized-dark", "Solarized Dark"},
	{"rose-pine", "Rosé Pine"},
	{"kanagawa-wave", "Kanagawa"},
	{"doom-one", "Doom One"},
	{"xcode-dark", "Xcode Dark"},
}

var syntaxThemes = buildThemes()

// activeTheme indexes syntaxThemes.
var activeTheme = 0

func buildThemes() []syntaxTheme {
	var out []syntaxTheme
	for _, n := range themeNames {
		if n.name == "upskale" {
			out = append(out, syntaxTheme{name: n.name, label: n.label, line: cSurface})
			continue
		}
		s := styles.Get(n.name)
		if s == nil || s == styles.Fallback {
			continue // not in this build of the highlighter
		}
		th := syntaxTheme{name: n.name, label: n.label, style: s, line: cSurface}
		if bg := s.Get(chroma.Background).Background; bg.IsSet() {
			th.bg = lipgloss.Color(bg.String())
			th.line = lipgloss.Color(bg.BrightenOrDarken(0.08).String())
		}
		out = append(out, th)
	}
	return out
}

func themeIndex(name string) int {
	for i, t := range syntaxThemes {
		if strings.EqualFold(t.name, name) || strings.EqualFold(t.label, name) {
			return i
		}
	}
	return -1
}

func curTheme() syntaxTheme { return syntaxThemes[activeTheme] }

// tokenStyleIn is how theme th draws a token.
func tokenStyleIn(th syntaxTheme, t chroma.TokenType) cst {
	if th.style == nil {
		return upskaleToken(t)
	}
	e := th.style.Get(t)
	c := cst{bold: e.Bold == chroma.Yes, italic: e.Italic == chroma.Yes, underline: e.Underline == chroma.Yes}
	switch {
	case e.Colour.IsSet():
		c.fg = lipgloss.Color(e.Colour.String())
	default:
		if txt := th.style.Get(chroma.Text).Colour; txt.IsSet() {
			c.fg = lipgloss.Color(txt.String())
		} else {
			c.fg = cText
		}
	}
	return c
}

const themeSample = `Button(label: "Hi ${user.name}", size: 12, onTap: Save()) // note`

// themeSampleLine is the sample, highlighted in th, w cells wide.
func themeSampleLine(th syntaxTheme, w int) string {
	var cells []cell
	l := lexerFor("sample.duet", themeSample)
	it, err := l.Tokenise(nil, themeSample)
	if err != nil {
		return themeSample
	}
	cells = append(cells, cell{' ', cst{bg: th.bg}})
	for tok := it(); tok != chroma.EOF; tok = it() {
		st := tokenStyleIn(th, tok.Type)
		st.bg = th.bg
		for _, r := range tok.Value {
			cells = append(cells, cell{r, st})
		}
	}
	for len(cells) < w {
		cells = append(cells, cell{' ', cst{bg: th.bg}})
	}
	if len(cells) > w {
		cells = cells[:w]
	}
	return renderCells(cells)
}

// setTheme switches the editor's theme and re-highlights open files.
func (m *model) setTheme(i int) {
	if i < 0 || i >= len(syntaxThemes) {
		return
	}
	activeTheme = i
	for _, t := range m.tabs {
		if t.isFile() {
			t.Edit.hlVer = -1
		}
	}
}

func (m *model) themeView() string {
	w := min(m.w-4, 96)
	rows := []string{"", sDim.Render("Each line is drawn in its theme. enter keeps the one you pick; esc goes back."), ""}
	for i, th := range syntaxThemes {
		mark := "  "
		if i == m.themeWas {
			mark = sGood.Render(gDone + " ")
		}
		label := fmt.Sprintf(" %-18s", th.label)
		if i == m.themeSel {
			label = sSelRow.Background(cAccent).Render(label)
		} else {
			label = sText.Render(label)
		}
		rows = append(rows, mark+label+" "+themeSampleLine(th, w-30))
	}
	rows = append(rows, "", sDim.Render("Also: /theme <name>"))
	return overlayCard("Editor theme", "↑↓ choose · enter set · esc cancel", rows, w, m.areaH())
}
