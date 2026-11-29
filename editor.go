package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
)

// Editor is one open text file. Rows are never modified in place: every
// edit builds a new row slice, so an undo snapshot only copies the outer
// slice.
type Editor struct {
	Path  string
	lines [][]rune
	row   int
	col   int // in runes
	want  int // visual column kept while moving up and down
	top   int
	left  int
	free  bool // scrolled with the mouse: don't snap back to the cursor
	dirty bool
	crlf  bool
	isNew bool

	ver      int
	hl       [][]span
	hlVer    int
	undo     []snapshot
	redo     []snapshot
	lastEdit time.Time
	lastKind string

	diags   []diag
	comp    *completion
	lsp     *lspConn
	lspVer  int
	indent  string
	gutter  int // width of the last rendered gutter, for mouse clicks
	message string

	lang     string // language name, worked out when the file opens
	noServer string // the language whose server isn't installed, if any

	folds     map[int]bool // folded block start lines (fold.go)
	shown     []int        // the file lines on screen, top to bottom, at the last render
	formatReq int          // the language server format request being waited on
	digits    int          // width of the line numbers at the last render
	editRow   int          // where the edit in progress started, to shift folds
	prevN     int          // line count before it
}

type snapshot struct {
	lines    [][]rune
	row, col int
}

type completion struct {
	all     []compItem
	items   []compItem
	sel     int
	start   int // column where the replaced word starts
	reqID   int
	fromLSP bool
}

const tabWidth = 4

func openEditor(path string) (*Editor, error) {
	e := &Editor{Path: path, hlVer: -1}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		e.isNew = true
		e.lines = [][]rune{{}}
	case err != nil:
		return nil, err
	default:
		if bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 {
			return nil, fmt.Errorf("%s looks like a binary file", filepath.Base(path))
		}
		if len(b) > 8<<20 {
			return nil, fmt.Errorf("%s is over 8 MB", filepath.Base(path))
		}
		text := string(b)
		e.crlf = strings.Contains(text, "\r\n")
		text = strings.ReplaceAll(text, "\r\n", "\n")
		for _, l := range strings.Split(text, "\n") {
			e.lines = append(e.lines, []rune(l))
		}
	}
	e.indent = detectIndent(path, e.lines)
	e.lang = langName(path, e.Text()) // once: matching against every lexer is slow
	return e, nil
}

func detectIndent(path string, lines [][]rune) string {
	smallest := 0
	for _, l := range lines {
		if len(l) > 0 && l[0] == '\t' {
			return "\t"
		}
		n := 0
		for n < len(l) && l[n] == ' ' {
			n++
		}
		if n > 0 && n < len(l) && (smallest == 0 || n < smallest) {
			smallest = n
		}
	}
	if smallest >= 2 && smallest <= 8 {
		return strings.Repeat(" ", smallest)
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go", ".mod":
		return "\t"
	case ".py", ".rs", ".java", ".cs", ".php":
		return "    "
	}
	return "  "
}

func (e *Editor) Text() string {
	parts := make([]string, len(e.lines))
	for i, l := range e.lines {
		parts[i] = string(l)
	}
	return strings.Join(parts, "\n")
}

func (e *Editor) Save() error {
	text := e.Text()
	if e.crlf {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	if err := os.MkdirAll(filepath.Dir(e.Path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(e.Path, []byte(text), 0o644); err != nil {
		return err
	}
	e.dirty, e.isNew = false, false
	e.message = "saved " + time.Now().Format("15:04:05")
	if e.lsp != nil {
		e.lsp.didSave(e.Path)
	}
	return nil
}

// ---- editing ---------------------------------------------------------------

// checkpoint records an undo step. Runs of typing within a second share one.
func (e *Editor) checkpoint(kind string) {
	e.editRow, e.prevN = e.row, len(e.lines)
	if !(kind == "type" && e.lastKind == "type" && time.Since(e.lastEdit) < time.Second) {
		e.undo = append(e.undo, snapshot{append([][]rune(nil), e.lines...), e.row, e.col})
		if len(e.undo) > 500 {
			e.undo = e.undo[1:]
		}
	}
	e.redo = nil
	e.lastKind, e.lastEdit = kind, time.Now()
}

func (e *Editor) changed() {
	e.ver++
	e.dirty = true
	e.free = false
	e.message = ""
	if n := len(e.lines); n != e.prevN && e.prevN > 0 {
		e.shiftFolds(e.editRow, n-e.prevN)
		e.prevN = n
	}
	e.reveal(e.row)
}

func (e *Editor) Undo() {
	if len(e.undo) == 0 {
		e.message = "nothing to undo"
		return
	}
	e.redo = append(e.redo, snapshot{append([][]rune(nil), e.lines...), e.row, e.col})
	s := e.undo[len(e.undo)-1]
	e.undo = e.undo[:len(e.undo)-1]
	e.lines, e.row, e.col = s.lines, s.row, s.col
	e.lastKind, e.folds, e.prevN = "", nil, 0
	e.changed()
}

func (e *Editor) Redo() {
	if len(e.redo) == 0 {
		e.message = "nothing to redo"
		return
	}
	e.undo = append(e.undo, snapshot{append([][]rune(nil), e.lines...), e.row, e.col})
	s := e.redo[len(e.redo)-1]
	e.redo = e.redo[:len(e.redo)-1]
	e.lines, e.row, e.col = s.lines, s.row, s.col
	e.lastKind, e.folds, e.prevN = "", nil, 0
	e.changed()
}

func (e *Editor) setLine(i int, r []rune) { e.lines[i] = r }

func join(parts ...[]rune) []rune {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	out := make([]rune, 0, n)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

var pairs = map[rune]rune{'(': ')', '[': ']', '{': '}', '"': '"'}

// Type inserts typed text; a single bracket gets its closing partner.
func (e *Editor) Type(s string) {
	rs := []rune(s)
	if len(rs) == 1 {
		line := e.lines[e.row]
		next := rune(0)
		if e.col < len(line) {
			next = line[e.col]
		}
		r := rs[0]
		// Typing a closer that's already there steps over it.
		if (r == ')' || r == ']' || r == '}' || r == '"') && next == r {
			e.col++
			e.want = e.visCol()
			return
		}
		if close, ok := pairs[r]; ok && (next == 0 || unicode.IsSpace(next) || strings.ContainsRune(")]},", next)) {
			if r != '"' || e.col == 0 || !isWord(line[e.col-1]) {
				e.checkpoint("type")
				e.setLine(e.row, join(line[:e.col], []rune{r, close}, line[e.col:]))
				e.col++
				e.want = e.visCol()
				e.changed()
				return
			}
		}
	}
	e.checkpoint("type")
	e.insert(rs)
}

// Paste inserts text as it is (no pairing, one undo step).
func (e *Editor) Paste(s string) {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	e.checkpoint("paste")
	e.insert([]rune(s))
}

func (e *Editor) insert(rs []rune) {
	line := e.lines[e.row]
	before, after := line[:e.col], line[e.col:]
	parts := strings.Split(string(rs), "\n")
	if len(parts) == 1 {
		e.setLine(e.row, join(before, rs, after))
		e.col += len(rs)
	} else {
		var nl [][]rune
		nl = append(nl, join(before, []rune(parts[0])))
		for _, p := range parts[1 : len(parts)-1] {
			nl = append(nl, []rune(p))
		}
		last := []rune(parts[len(parts)-1])
		nl = append(nl, join(last, after))
		e.lines = append(e.lines[:e.row], append(nl, e.lines[e.row+1:]...)...)
		e.row += len(parts) - 1
		e.col = len(last)
	}
	e.want = e.visCol()
	e.changed()
}

// Newline splits the line, keeping its indentation, and opens a block
// after a bracket.
func (e *Editor) Newline() {
	e.checkpoint("newline")
	line := e.lines[e.row]
	ind := leadingSpace(line)
	if len(ind) > e.col {
		ind = ind[:e.col]
	}
	before, after := line[:e.col], line[e.col:]
	inner := append([]rune(nil), ind...)
	opener := len(before) > 0 && strings.ContainsRune("([{", before[len(before)-1])
	if opener {
		inner = append(inner, []rune(e.indent)...)
	}
	rows := [][]rune{before, join(inner, trimLeftSpace(after))}
	if opener && len(after) > 0 && strings.ContainsRune(")]}", after[0]) {
		rows = [][]rune{before, inner, join(ind, after)}
	}
	e.lines = append(e.lines[:e.row], append(rows, e.lines[e.row+1:]...)...)
	e.row++
	e.col = len(inner)
	e.want = e.visCol()
	e.changed()
}

func (e *Editor) Backspace() {
	if e.col == 0 && e.row == 0 {
		return
	}
	e.checkpoint("delete")
	line := e.lines[e.row]
	if e.col > 0 {
		n := 1
		// Inside leading indentation, delete a whole indent step.
		if ind := leadingSpace(line); e.col <= len(ind) && e.indent != "\t" && e.col >= len(e.indent) && strings.Trim(string(line[:e.col]), " ") == "" {
			n = (e.col-1)%len(e.indent) + 1
		}
		// Deleting an opener right before its closer removes both.
		if close, ok := pairs[line[e.col-1]]; ok && e.col < len(line) && line[e.col] == close {
			e.setLine(e.row, join(line[:e.col-1], line[e.col+1:]))
		} else {
			e.setLine(e.row, join(line[:e.col-n], line[e.col:]))
		}
		e.col -= n
	} else {
		prev := e.lines[e.row-1]
		e.col = len(prev)
		e.lines[e.row-1] = join(prev, line)
		e.lines = append(e.lines[:e.row], e.lines[e.row+1:]...)
		e.row--
	}
	e.want = e.visCol()
	e.changed()
}

func (e *Editor) Delete() {
	line := e.lines[e.row]
	if e.col >= len(line) && e.row == len(e.lines)-1 {
		return
	}
	e.checkpoint("delete")
	if e.col < len(line) {
		e.setLine(e.row, join(line[:e.col], line[e.col+1:]))
	} else {
		e.lines[e.row] = join(line, e.lines[e.row+1])
		e.lines = append(e.lines[:e.row+1], e.lines[e.row+2:]...)
	}
	e.changed()
}

func (e *Editor) Indent() {
	e.checkpoint("indent")
	line := e.lines[e.row]
	if strings.TrimSpace(string(line[:e.col])) == "" {
		e.setLine(e.row, join([]rune(e.indent), line))
		e.col += len([]rune(e.indent))
	} else {
		e.insert([]rune(e.indent))
		return
	}
	e.want = e.visCol()
	e.changed()
}

func (e *Editor) Dedent() {
	line := e.lines[e.row]
	n := 0
	if len(line) > 0 && line[0] == '\t' {
		n = 1
	} else {
		for n < len(line) && n < max(1, len(e.indent)) && line[n] == ' ' {
			n++
		}
	}
	if n == 0 {
		return
	}
	e.checkpoint("indent")
	e.setLine(e.row, append([]rune(nil), line[n:]...))
	e.col = max(0, e.col-n)
	e.want = e.visCol()
	e.changed()
}

func (e *Editor) DeleteLine() {
	e.checkpoint("line")
	if len(e.lines) == 1 {
		e.lines = [][]rune{{}}
	} else {
		e.lines = append(e.lines[:e.row], e.lines[e.row+1:]...)
		e.row = min(e.row, len(e.lines)-1)
	}
	e.col = e.colFromVis(e.want)
	e.changed()
}

func (e *Editor) DuplicateLine() {
	e.checkpoint("line")
	dup := append([]rune(nil), e.lines[e.row]...)
	e.lines = append(e.lines[:e.row+1], append([][]rune{dup}, e.lines[e.row+1:]...)...)
	e.row++
	e.changed()
}

// ---- movement --------------------------------------------------------------

func (e *Editor) Move(key string, page int) {
	e.free = false
	e.lastKind = ""
	line := e.lines[e.row]
	switch key {
	case "left":
		if e.col > 0 {
			e.col--
		} else if e.row > 0 {
			e.row = e.step(e.row, -1)
			e.col = len(e.lines[e.row])
		}
	case "right":
		if e.col < len(line) {
			e.col++
		} else if next := e.step(e.row, 1); next != e.row {
			e.row = next
			e.col = 0
		}
	case "home":
		ind := len(leadingSpace(line))
		if e.col == ind {
			e.col = 0
		} else {
			e.col = ind
		}
	case "end":
		e.col = len(line)
	case "up", "down", "pgup", "pgdown":
		d := map[string]int{"up": -1, "down": 1, "pgup": -page, "pgdown": page}[key]
		e.row = e.step(e.row, d) // a folded block is one line
		e.col = e.colFromVis(e.want)
		return
	}
	e.want = e.visCol()
}

func (e *Editor) Goto(row, col int) {
	e.row = max(0, min(len(e.lines)-1, row))
	e.reveal(e.row)
	e.col = max(0, min(len(e.lines[e.row]), col))
	e.want = e.visCol()
	e.free = false
}

func (e *Editor) Scroll(d int) {
	e.free = true
	e.top = e.step(e.top, d)
}

// ---- columns ---------------------------------------------------------------

func runeW(r rune) int {
	if r == '\t' {
		return tabWidth
	}
	return max(1, runewidth.RuneWidth(r))
}

func visOf(line []rune, col int) int {
	v := 0
	for _, r := range line[:min(col, len(line))] {
		if r == '\t' {
			v += tabWidth - v%tabWidth
		} else {
			v += runeW(r)
		}
	}
	return v
}

func (e *Editor) visCol() int { return visOf(e.lines[e.row], e.col) }

func (e *Editor) colFromVis(target int) int {
	line := e.lines[e.row]
	v := 0
	for i, r := range line {
		w := runeW(r)
		if r == '\t' {
			w = tabWidth - v%tabWidth
		}
		if v+w > target {
			return i
		}
		v += w
	}
	return len(line)
}

func leadingSpace(l []rune) []rune {
	n := 0
	for n < len(l) && (l[n] == ' ' || l[n] == '\t') {
		n++
	}
	return l[:n]
}

func trimLeftSpace(l []rune) []rune { return l[len(leadingSpace(l)):] }

func isWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// wordStart is where the identifier ending at the cursor begins.
func (e *Editor) wordStart() int {
	line := e.lines[e.row]
	i := e.col
	for i > 0 && isWord(line[i-1]) {
		i--
	}
	return i
}

func (e *Editor) prefix() string { return string(e.lines[e.row][e.wordStart():e.col]) }

// ---- completion ------------------------------------------------------------

// wordItems completes from identifiers already in the file.
func (e *Editor) wordItems() []compItem {
	seen := map[string]bool{}
	var out []compItem
	cur := e.prefix()
	for i, l := range e.lines {
		start := -1
		for j := 0; j <= len(l); j++ {
			if j < len(l) && isWord(l[j]) {
				if start < 0 {
					start = j
				}
				continue
			}
			if start >= 0 && j-start >= 3 {
				w := string(l[start:j])
				if !seen[w] && !(i == e.row && j == e.col) && w != cur && !unicode.IsDigit(rune(w[0])) {
					seen[w] = true
					out = append(out, compItem{label: w, detail: "in this file", insert: w})
				}
			}
			start = -1
		}
		if len(out) > 4000 {
			break
		}
	}
	return out
}

// filter narrows the completion list to the current prefix.
func (e *Editor) filter() {
	c := e.comp
	if c == nil {
		return
	}
	if c.fromLSP && c.all == nil {
		return // still waiting for the language server's answer
	}
	p := strings.ToLower(e.prefix())
	var starts, contains []compItem
	for _, it := range c.all {
		l := strings.ToLower(it.label)
		switch {
		case p == "" || strings.HasPrefix(l, p):
			starts = append(starts, it)
		case len(p) >= 2 && strings.Contains(l, p):
			contains = append(contains, it)
		}
	}
	// Closest first: an exact-case prefix, then the shortest name.
	pc := e.prefix()
	sort.SliceStable(starts, func(i, j int) bool {
		ei, ej := strings.HasPrefix(starts[i].label, pc), strings.HasPrefix(starts[j].label, pc)
		if ei != ej {
			return ei
		}
		return len(starts[i].label) < len(starts[j].label)
	})
	c.items = append(starts, contains...)
	if len(c.items) > 200 {
		c.items = c.items[:200]
	}
	if len(c.items) == 0 || (len(c.items) == 1 && strings.EqualFold(c.items[0].label, e.prefix())) {
		e.comp = nil
		return
	}
	c.sel = min(c.sel, len(c.items)-1)
	c.start = e.wordStart()
}

func (e *Editor) Accept() {
	c := e.comp
	if c == nil || len(c.items) == 0 {
		return
	}
	text, cur := expandSnippet(c.items[c.sel].insert)
	e.checkpoint("complete")
	line := e.lines[e.row]
	start := e.wordStart()
	rs := []rune(text)
	// Don't double a closing bracket the editor already added.
	after := line[e.col:]
	if n := len(rs); n > 0 && len(after) > 0 && rs[n-1] == after[0] && strings.ContainsRune(")]}", after[0]) && cur < n {
		after = after[1:]
	}
	e.setLine(e.row, join(line[:start], rs, after))
	e.col = start + cur
	e.want = e.visCol()
	e.comp = nil
	e.changed()
}

// ---- rendering -------------------------------------------------------------

// cst is a comparable cell style, so runs of equal cells render as one.
type cst struct {
	fg, bg                           lipgloss.Color
	bold, italic, underline, reverse bool
}

var styleCache = map[cst]lipgloss.Style{}

func (c cst) style() lipgloss.Style {
	if s, ok := styleCache[c]; ok {
		return s
	}
	s := lipgloss.NewStyle().Bold(c.bold).Italic(c.italic).Underline(c.underline).Reverse(c.reverse)
	if c.fg != "" {
		s = s.Foreground(c.fg)
	}
	if c.bg != "" {
		s = s.Background(c.bg)
	}
	styleCache[c] = s
	return s
}

type cell struct {
	r rune
	s cst
}

func renderCells(cells []cell) string {
	var b strings.Builder
	for i := 0; i < len(cells); {
		j := i
		var run strings.Builder
		for j < len(cells) && cells[j].s == cells[i].s {
			run.WriteRune(cells[j].r)
			j++
		}
		b.WriteString(cells[i].s.style().Render(run.String()))
		i = j
	}
	return b.String()
}

func diagColor(sev int) lipgloss.Color {
	switch sev {
	case 1:
		return cDanger
	case 2:
		return cOffset
	}
	return cBlue
}

// Render draws the visible part of the file as exactly h lines of w cells.
func (e *Editor) Render(w, h int, focused bool, accent lipgloss.Color) []string {
	if e.hlVer != e.ver {
		e.hl = highlightLines(e.Path, e.Text())
		e.hlVer = e.ver
	}
	folded := e.foldSpans()
	if hiddenBy(folded, e.row) >= 0 {
		e.reveal(e.row)
		folded = e.foldSpans()
	}
	digits := len(fmt.Sprint(len(e.lines)))
	gw := digits + 3 // number, fold marker, problem marker, space
	e.gutter, e.digits = gw, digits
	tw := max(1, w-gw)

	// Keep the cursor on screen unless the view was scrolled by hand.
	e.top = max(0, min(e.top, max(0, len(e.lines)-1)))
	if hb := hiddenBy(folded, e.top); hb >= 0 {
		e.top = hb
	}
	if !e.free {
		if e.row < e.top {
			e.top = e.row
		} else if visibleCount(folded, e.top, e.row, h) >= h {
			e.top = stepSpans(folded, len(e.lines), e.row, -(h - 1))
		}
		if cv := e.visCol(); cv < e.left {
			e.left = cv
		} else if cv >= e.left+tw {
			e.left = cv - tw + 1
		}
	}
	// The lines on screen: a folded block shows as its first line.
	rows := make([]int, 0, h)
	for r := e.top; len(rows) < h; {
		rows = append(rows, r)
		next := stepSpans(folded, len(e.lines), r, 1)
		if next == r {
			break
		}
		r = next
	}
	e.shown = rows

	rowDiag := map[int]diag{}
	for _, d := range e.diags {
		at := d.line
		if hb := hiddenBy(folded, at); hb >= 0 {
			at = hb // a problem inside a folded block marks its first line
		}
		if old, ok := rowDiag[at]; !ok || d.severity < old.severity {
			rowDiag[at] = d
		}
	}

	grid := make([][]cell, h)
	for y := 0; y < h; y++ {
		r := len(e.lines)
		if y < len(rows) {
			r = rows[y]
		}
		row := make([]cell, 0, w)
		if r >= len(e.lines) {
			row = append(row, cell{'~', cst{fg: cHairline}})
			for len(row) < w {
				row = append(row, cell{' ', cst{}})
			}
			grid[y] = row
			continue
		}
		current := r == e.row
		num := fmt.Sprintf("%*d", digits, r+1)
		ns := cst{fg: cSteel}
		if current {
			ns = cst{fg: accent, bold: true}
		}
		for _, ch := range num {
			row = append(row, cell{ch, ns})
		}
		_, isFolded := folded[r]
		switch {
		case isFolded:
			row = append(row, cell{'►', cst{fg: accent, bold: true}})
		case e.foldable(r):
			row = append(row, cell{'▼', cst{fg: cHairline}})
		default:
			row = append(row, cell{' ', cst{}})
		}
		if d, ok := rowDiag[r]; ok {
			row = append(row, cell{'●', cst{fg: diagColor(d.severity)}})
		} else {
			row = append(row, cell{' ', cst{}})
		}
		row = append(row, cell{' ', cst{}})

		bg := curTheme().bg
		if current && focused {
			bg = curTheme().line
		}
		// Expand the highlighted line into cells, then window it.
		var line []cell
		col, vis := 0, 0
		var spans []span
		if r < len(e.hl) {
			spans = e.hl[r]
		}
		for _, sp := range spans {
			base := sp.style
			for _, ch := range sp.text {
				st := base
				for _, d := range e.diags {
					if d.line <= r && r <= d.endLine && (d.line < r || col >= d.col) && (d.endLine > r || col < max(d.endCol, d.col+1)) {
						st.underline = true
						if d.severity == 1 {
							st.fg = cDanger
						}
					}
				}
				st.bg = bg
				if ch == '\t' {
					n := tabWidth - vis%tabWidth
					for k := 0; k < n; k++ {
						line = append(line, cell{' ', st})
					}
					vis += n
				} else {
					line = append(line, cell{ch, st})
					vis += runeW(ch)
					for k := 1; k < runeW(ch); k++ {
						line = append(line, cell{0, st}) // placeholder for wide runes
					}
				}
				col++
			}
		}
		// A folded block: "Page( … 12 lines )".
		if end, ok := folded[r]; ok {
			tag := cst{fg: cText, bg: cHairline}
			for _, ch := range fmt.Sprintf(" … %d lines ", end-r) {
				line = append(line, cell{ch, tag})
			}
			if closer := strings.TrimSpace(string(e.lines[end])); closer != "" && strings.ContainsRune(")]}", rune(closer[0])) {
				for _, ch := range closer {
					line = append(line, cell{ch, cst{fg: cSteel, bg: bg}})
				}
			}
		}
		// The cursor sits after the last character too.
		if current && focused {
			cv := visOf(e.lines[r], e.col)
			for len(line) <= cv {
				line = append(line, cell{' ', cst{bg: bg}})
			}
			line[cv].s = cst{fg: cInk, bg: accent, bold: true}
			if line[cv].r == 0 {
				line[cv].r = ' '
			}
		}
		for x := e.left; x < e.left+tw; x++ {
			if x < len(line) {
				if line[x].r != 0 {
					row = append(row, line[x])
				}
			} else {
				row = append(row, cell{' ', cst{bg: bg}})
			}
		}
		grid[y] = row
	}

	// The completion popup, drawn over the text below (or above) the cursor.
	if c := e.comp; c != nil && focused && len(c.items) > 0 {
		n := min(8, len(c.items))
		first := max(0, min(c.sel-n+1, len(c.items)-n))
		if c.sel < first {
			first = c.sel
		}
		labelW, detailW := 0, 0
		for _, it := range c.items[first : first+n] {
			labelW = max(labelW, runewidth.StringWidth(it.label))
			detailW = max(detailW, runewidth.StringWidth(it.detail))
		}
		pw := min(tw-1, labelW+min(detailW, 28)+5)
		cy := 0
		for i, r := range rows {
			if r == e.row {
				cy = i
			}
		}
		y0 := cy + 1
		if y0+n > h && cy-n >= 0 {
			y0 = cy - n
		}
		x0 := gw + max(0, visOf(e.lines[e.row], c.start)-e.left)
		if x0+pw > w {
			x0 = max(gw, w-pw)
		}
		for i := 0; i < n && y0+i < h; i++ {
			it := c.items[first+i]
			ls, ds := cst{fg: cText, bg: cHairline}, cst{fg: cSteel, bg: cHairline}
			if first+i == c.sel {
				ls, ds = cst{fg: cInk, bg: accent, bold: true}, cst{fg: cInk, bg: accent}
			}
			var cells []cell
			cells = append(cells, cell{' ', ls})
			for _, ch := range runewidth.Truncate(it.label, pw-2, "…") {
				cells = append(cells, cell{ch, ls})
			}
			for len(cells) < labelW+3 && len(cells) < pw {
				cells = append(cells, cell{' ', ls})
			}
			for _, ch := range runewidth.Truncate(it.detail, max(0, pw-len(cells)-1), "…") {
				cells = append(cells, cell{ch, ds})
			}
			for len(cells) < pw {
				cells = append(cells, cell{' ', ds})
			}
			row := grid[y0+i]
			for k, cl := range cells {
				if x0+k < len(row) {
					row[x0+k] = cl
				}
			}
		}
	}

	// Everything not drawn on its own background takes the theme's.
	if themeBg := curTheme().bg; themeBg != "" {
		for _, row := range grid {
			for i := range row {
				if row[i].s.bg == "" {
					row[i].s.bg = themeBg
				}
			}
		}
	}
	out := make([]string, h)
	for y, row := range grid {
		out[y] = renderCells(row)
	}
	return out
}

// diagAt is the most severe problem on the cursor's line.
func (e *Editor) diagAt() (diag, bool) {
	var best diag
	found := false
	for _, d := range e.diags {
		if d.line <= e.row && e.row <= d.endLine && (!found || d.severity < best.severity) {
			best, found = d, true
		}
	}
	return best, found
}
