package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// File tabs: an Agent with Edit set is an open file rather than a Claude
// session. It sits in the tab bar and in panes like any agent.

func (a *Agent) isFile() bool { return a.Edit != nil }

// openFile opens path in a file tab (or shows the tab it's already in). An
// agent alone on screen gets the file beside it in a second pane.
func (m *model) openFile(path, root string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	for i, t := range m.tabs {
		if t.isFile() && strings.EqualFold(t.Edit.Path, abs) {
			m.show(i)
			return nil
		}
	}
	e, err := openEditor(abs)
	if err != nil {
		return err
	}
	if root == "" {
		root = filepath.Dir(abs)
	}
	t := newAgent(filepath.Base(abs), root, "", "")
	t.Edit = e
	m.addTab(t)
	m.attachLSP(t)
	if m.layoutN == 1 && !m.cur().isFile() {
		m.layoutN = 2
		m.normalize()
	}
	// An empty pane first, then the pane after the focused one.
	slot := -1
	for j, p := range m.panes {
		if p == nil {
			slot = j
			break
		}
	}
	if slot < 0 {
		slot = m.focus
		if !m.cur().isFile() && len(m.panes) > 1 {
			slot = (m.focus + 1) % len(m.panes)
		}
	}
	m.panes[slot] = t
	m.focus = slot
	m.active = len(m.tabs) - 1
	m.normalize()
	m.styleInput()
	m.save()
	if e.isNew {
		m.note("new file " + abs + " · ctrl+s creates it")
	}
	return nil
}

func (m *model) attachLSP(t *Agent) {
	spec, ok := serverFor(t.Edit.Path, t.Cwd)
	if !ok {
		t.Edit.noServer = spec.lang // looked up once: searching PATH is slow on Windows
		return
	}
	key := t.Cwd + "|" + spec.lang
	c := m.lsps[key]
	if c == nil {
		c = startLSP(spec, t.Cwd, m.send)
		m.lsps[key] = c
	}
	t.Edit.lsp = c
	t.Edit.lspVer = t.Edit.ver
	c.didOpen(t.Edit.Path, t.Edit.Text(), t.Edit.ver)
}

// syncLSP sends the file's text after an edit.
func (m *model) syncLSP(e *Editor) {
	if e.lsp != nil && e.lspVer != e.ver {
		e.lspVer = e.ver
		e.lsp.didChange(e.Path, e.Text(), e.ver+1)
	}
}

func (m *model) dirtyFiles() []string {
	var out []string
	for _, t := range m.tabs {
		if t.isFile() && t.Edit.dirty {
			out = append(out, t.Name)
		}
	}
	return out
}

// requestCompletion asks the language server (or the file's own words).
func (m *model) requestCompletion(e *Editor, manual bool) {
	line := e.lines[e.row]
	var last rune
	if e.col > 0 {
		last = line[e.col-1]
	}
	if e.lsp != nil && e.lsp.dead == "" {
		trigger := last != 0 && last != ' ' && strings.ContainsRune(e.lsp.trigger, last)
		if manual || trigger || (isWord(last) && e.comp == nil) {
			m.syncLSP(e)
			id := e.lsp.complete(e.Path, e.row, e.col)
			if e.comp == nil || trigger || manual {
				e.comp = &completion{reqID: id, fromLSP: true, start: e.wordStart()}
			} else {
				e.comp.reqID = id
			}
			return
		}
		if e.comp != nil {
			e.filter()
		}
		return
	}
	if manual || len([]rune(e.prefix())) >= 2 {
		e.comp = &completion{all: e.wordItems()}
		e.filter()
	} else {
		e.comp = nil
	}
}

// editorKey handles a key for a focused file tab.
func (m *model) editorKey(t *Agent, k tea.KeyMsg) tea.Cmd {
	e := t.Edit
	s := k.String()
	page := max(1, m.paneH(t)-1)
	if c := e.comp; c != nil && len(c.items) > 0 {
		switch s {
		case "up":
			c.sel = (c.sel - 1 + len(c.items)) % len(c.items)
			return nil
		case "down":
			c.sel = (c.sel + 1) % len(c.items)
			return nil
		case "tab", "enter":
			e.Accept()
			m.syncLSP(e)
			return nil
		case "esc":
			e.comp = nil
			return nil
		}
	}
	typed := false
	switch s {
	case "ctrl+s":
		if err := e.Save(); err != nil {
			m.note("save failed: " + err.Error())
		} else {
			m.note("saved " + e.Path)
		}
		m.save()
	case "ctrl+z":
		e.Undo()
	case "ctrl+y":
		e.Redo()
	case "ctrl+k":
		e.DeleteLine()
	case "ctrl+d":
		e.DuplicateLine()
	case "ctrl+@", "ctrl+ ", "ctrl+space":
		m.requestCompletion(e, true)
		return nil
	case "esc":
		e.comp = nil
	case "enter":
		e.Newline()
	case "backspace", "ctrl+h":
		e.Backspace()
		typed = e.comp != nil
	case "delete":
		e.Delete()
	case "tab":
		e.Indent()
	case "shift+tab":
		e.Dedent()
	case "left", "right", "up", "down", "home", "end", "pgup", "pgdown":
		e.Move(s, page)
		e.comp = nil
	case "ctrl+a":
		e.Move("home", page)
	case "ctrl+e":
		e.Move("end", page)
	case "ctrl+b":
		e.ToggleFold()
	case "f9":
		if len(e.folds) > 0 {
			e.UnfoldAll()
		} else {
			e.FoldAll()
		}
	case "alt+f", "f10":
		e.comp = nil
		return m.formatFile(t)
	default:
		if k.Alt {
			return nil // alt+letter: a shortcut, never text
		}
		if k.Type == tea.KeyRunes || k.Type == tea.KeySpace {
			text := string(k.Runes)
			if k.Type == tea.KeySpace {
				text = " "
			}
			if k.Paste || len(k.Runes) > 1 {
				e.Paste(text)
			} else {
				e.Type(text)
				typed = true
			}
		}
	}
	m.syncLSP(e)
	if typed {
		m.requestCompletion(e, false)
	} else if s != "backspace" {
		e.comp = nil
	}
	return nil
}

// ---- quick open ------------------------------------------------------------

var skipDirs = map[string]bool{".git": true, "node_modules": true, ".dart_tool": true, "build": true, "dist": true,
	".duet": true, ".flux": true, ".next": true, "vendor": true, "target": true, "__pycache__": true, ".idea": true,
	".vscode": true, ".venv": true, "venv": true, ".gradle": true, "Pods": true, ".svelte-kit": true}

func listFiles(root string) []string {
	var out []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), "release")) {
				return filepath.SkipDir
			}
			return nil
		}
		if rel, err := filepath.Rel(root, p); err == nil {
			out = append(out, filepath.ToSlash(rel))
		}
		if len(out) >= 30000 {
			return filepath.SkipAll
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// fuzzyScore: -1 when q isn't a subsequence of s; higher is better.
func fuzzyScore(s, q string) int {
	if q == "" {
		return 0
	}
	ls, lq := strings.ToLower(s), strings.ToLower(q)
	base := ls[strings.LastIndex(ls, "/")+1:]
	score, i, run := 0, 0, 0
	for j := 0; j < len(ls) && i < len(lq); j++ {
		if ls[j] == lq[i] {
			i++
			run++
			score += run * 2
			if j == 0 || strings.ContainsRune("/_-. ", rune(ls[j-1])) {
				score += 5
			}
		} else {
			run = 0
		}
	}
	if i < len(lq) {
		return -1
	}
	if strings.Contains(base, lq) {
		score += 40
	}
	return score - len(ls)/8
}

func (m *model) openFinder() tea.Cmd {
	root := m.cur().Cwd
	m.finderRoot = root
	m.finderAll = listFiles(root)
	m.finderSel = 0
	q := textinput.New()
	q.Prompt = gYou + " "
	q.Placeholder = "type part of a file name · or a new path to create it"
	q.CharLimit = 0
	q.Width = 60
	m.finder = q
	m.refilter()
	m.overlay = ovFiles
	return m.finder.Focus()
}

func (m *model) refilter() {
	q := strings.TrimSpace(m.finder.Value())
	type scored struct {
		p string
		s int
	}
	var hits []scored
	for _, p := range m.finderAll {
		if s := fuzzyScore(p, q); s >= 0 {
			hits = append(hits, scored{p, s})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].s > hits[j].s })
	m.finderHits = m.finderHits[:0]
	for _, h := range hits[:min(len(hits), 200)] {
		m.finderHits = append(m.finderHits, h.p)
	}
	m.finderSel = min(m.finderSel, max(0, len(m.finderHits)-1))
}

func (m *model) onFinderKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc", "ctrl+f":
		m.overlay = ovNone
		return m, nil
	case "up":
		if m.finderSel > 0 {
			m.finderSel--
		}
		return m, nil
	case "down":
		if m.finderSel < len(m.finderHits)-1 {
			m.finderSel++
		}
		return m, nil
	case "enter":
		q := strings.TrimSpace(m.finder.Value())
		var target string
		switch {
		case len(m.finderHits) > 0:
			target = filepath.Join(m.finderRoot, filepath.FromSlash(m.finderHits[m.finderSel]))
		case q != "":
			target = q
			if !filepath.IsAbs(target) {
				target = filepath.Join(m.finderRoot, filepath.FromSlash(q))
			}
		default:
			return m, nil
		}
		m.overlay = ovNone
		if err := m.openFile(target, m.finderRoot); err != nil {
			m.note(err.Error())
		}
		return m, m.tick()
	}
	var cmd tea.Cmd
	m.finder, cmd = m.finder.Update(k)
	m.finderSel = 0
	m.refilter()
	return m, cmd
}

func (m *model) finderView() string {
	w := min(m.w-4, 90)
	rows := []string{"", m.finder.View(), ""}
	n := max(3, min(len(m.finderHits), m.areaH()-10))
	first := max(0, m.finderSel-n+1)
	for i := first; i < min(len(m.finderHits), first+n); i++ {
		p := m.finderHits[i]
		dir, base := "", p
		if k := strings.LastIndex(p, "/"); k >= 0 {
			dir, base = p[:k+1], p[k+1:]
		}
		line := sStrong.Render(base) + sDim.Render("  "+dir)
		if i == m.finderSel {
			plain := base + "  " + dir
			line = sSelRow.Background(m.cur().color()).Render(" " + ansi.Truncate(plain, w-7, "…") + strings.Repeat(" ", max(0, w-7-lipgloss.Width(plain))))
		} else {
			line = " " + line
		}
		rows = append(rows, line)
	}
	if len(m.finderHits) == 0 {
		if q := strings.TrimSpace(m.finder.Value()); q != "" {
			rows = append(rows, sDim.Render(" no match · enter creates ")+sStrong.Render(q))
		} else {
			rows = append(rows, sDim.Render(" no files here"))
		}
	}
	rows = append(rows, "", sDim.Render(fmt.Sprintf(" %d of %d files in %s", len(m.finderHits), len(m.finderAll), shortPath(m.finderRoot, w-30))))
	return overlayCard("Open file", "↑↓ choose · enter open · esc cancel", rows, w, m.areaH())
}

// ---- file tab views ----------------------------------------------------------

func (m *model) fileFoot(t *Agent) string {
	e := t.Edit
	parts := []string{fmt.Sprintf("Ln %d, Col %d", e.row+1, e.visCol()+1), e.lang}
	switch {
	case e.dirty:
		parts = append(parts, sWarn.Render("modified"))
	case e.isNew:
		parts = append(parts, sWarn.Render("new file"))
	}
	errs, warns := 0, 0
	for _, d := range e.diags {
		if d.severity == 1 {
			errs++
		} else if d.severity == 2 {
			warns++
		}
	}
	if errs > 0 {
		parts = append(parts, sErr.Bold(true).Render(fmt.Sprintf("%s %d", gFail, errs)))
	}
	if warns > 0 {
		parts = append(parts, sWarn.Render(fmt.Sprintf("! %d", warns)))
	}
	return sDim.Render(strings.Join(parts, " · "))
}

func (m *model) lspState(e *Editor) string {
	switch {
	case e.lsp == nil && e.noServer != "":
		return sDim.Render("no " + e.noServer + " language server · word completion")
	case e.lsp == nil:
		return sDim.Render("word completion")
	case e.lsp.dead != "":
		return sErr.Render(e.lsp.dead)
	case !e.lsp.ready:
		return sWarn.Render("starting " + filepath.Base(e.lsp.spec.cmd[0]) + "…")
	}
	return sGood.Render(filepath.Base(strings.TrimSuffix(e.lsp.spec.cmd[0], filepath.Ext(e.lsp.spec.cmd[0]))) + " ready")
}

func (m *model) fileSidebar(t *Agent) string {
	e := t.Edit
	inner := sidebarW - 4
	ac := colored(t.color())
	rel, err := filepath.Rel(t.Cwd, e.Path)
	if err != nil || strings.HasPrefix(rel, "..") {
		rel = e.Path
	}
	info := []string{
		sLabel.Render("file  ") + sText.Render(shortPath(filepath.ToSlash(rel), inner-6)),
		sLabel.Render("lang  ") + sText.Render(e.lang),
		sLabel.Render("lines ") + sText.Render(fmt.Sprint(len(e.lines))) + sDim.Render(map[bool]string{true: " · CRLF", false: " · LF"}[e.crlf]),
		sLabel.Render("lsp   ") + m.lspState(e),
	}
	state := sDim.Render("saved")
	if e.dirty {
		state = sWarn.Bold(true).Render("modified · ctrl+s")
	} else if e.isNew {
		state = sWarn.Render("not on disk yet")
	}
	info = append(info, sLabel.Render("state ")+state)
	fileCard := card(ac.Bold(true).Render(fmt.Sprintf("≡ %d %s", m.tabIndex(t)+1, t.Name)), sDim.Render("ctrl+f open"), strings.Join(info, "\n"), sidebarW, 0, t.color())

	var probs []string
	ds := append([]diag(nil), e.diags...)
	sort.Slice(ds, func(i, j int) bool {
		if ds[i].severity != ds[j].severity {
			return ds[i].severity < ds[j].severity
		}
		return ds[i].line < ds[j].line
	})
	for _, d := range ds {
		probs = append(probs, colored(diagColor(d.severity)).Render(fmt.Sprintf("%d:%d ", d.line+1, d.col+1))+sText.Render(d.msg))
	}
	if len(probs) == 0 {
		probs = []string{sGood.Render(gDone + " no problems")}
		if e.lsp == nil {
			probs = []string{sDim.Render("Problems show here when a"), sDim.Render("language server is running.")}
		}
	}
	h := max(4, m.areaH()-lipgloss.Height(fileCard))
	title := sStrong.Render("Problems")
	if len(ds) > 0 {
		title += sDim.Render(fmt.Sprintf(" %d", len(ds)))
	}
	return lipgloss.JoinVertical(lipgloss.Left, fileCard, card(title, "", strings.Join(probs, "\n"), sidebarW, h, cSteel))
}

// fileInputCard replaces the message box while a file has focus.
func (m *model) fileInputCard(t *Agent) string {
	e := t.Edit
	title := colored(t.color()).Bold(true).Render(fmt.Sprintf("≡ editing %s", t.Name)) + "  " +
		lipgloss.NewStyle().Foreground(cText).Background(cHairline).Padding(0, 1).Render(e.lang)
	if e.dirty {
		title += " " + lipgloss.NewStyle().Foreground(cInk).Background(cOffset).Bold(true).Padding(0, 1).Render("modified")
	}
	lines := make([]string, m.input.Height())
	if d, ok := e.diagAt(); ok {
		lines[0] = colored(diagColor(d.severity)).Bold(true).Render(fmt.Sprintf("line %d: ", d.line+1)) + sText.Render(d.msg)
	} else if e.message != "" {
		lines[0] = sGood.Render(e.message)
	} else {
		lines[0] = sDim.Render("Type to edit. Completions pop up as you type: ↑↓ choose, tab or enter accepts.")
	}
	if len(lines) > 1 {
		lines[1] = sDim.Render("Tap ") + sKey.Render("ctrl") + sDim.Render(" (or F1) for every shortcut: save, undo, fold, format, themes, panes and more.")
	}
	foot := m.fileFoot(t)
	return card(title, foot, strings.Join(lines, "\n"), m.w, m.input.Height()+2, t.color())
}

func (m *model) filePane(t *Agent, j int, r rect) string {
	e := t.Edit
	focused := j == m.focus
	rows := e.Render(r.w-4, r.h-2, focused, t.color())
	m.selectFile(t, rows, r.w-4)
	body := strings.Join(rows, "\n")
	name := t.Name
	if e.dirty {
		name += "*"
	}
	border := cSteel
	title := colored(t.color()).Render(fmt.Sprintf("≡ %d %s", m.tabIndex(t)+1, name))
	if focused {
		border = t.color()
		title = colored(t.color()).Bold(true).Render(fmt.Sprintf("%s ≡ %d %s", gActive, m.tabIndex(t)+1, name))
	}
	if r.w >= 60 {
		rel, err := filepath.Rel(t.Cwd, filepath.Dir(e.Path))
		if err == nil && !strings.HasPrefix(rel, "..") && rel != "." {
			title += sDim.Render("  " + shortPath(filepath.ToSlash(rel)+"/", max(10, r.w-lipgloss.Width(title)-10)))
		}
	}
	return card(title, m.fileFoot(t), body, r.w, r.h, border)
}

// clickFile places the cursor where a pane was clicked.
func (m *model) clickFile(t *Agent, r rect, x, y int) {
	e := t.Edit
	i := y - r.y - 1
	if i < 0 || i >= len(e.shown) {
		return
	}
	row := e.shown[i]
	// The ►/▼ beside the line number folds or unfolds that block.
	if x == r.x+2+e.digits {
		e.row = row
		e.ToggleFold()
		e.comp = nil
		return
	}
	vis := e.left + (x - r.x - 2 - e.gutter)
	e.Goto(row, 0)
	e.col = e.colFromVis(max(0, vis))
	e.want = e.visCol()
	e.comp = nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
