package main

import "strings"

// Code folding. A block is a line followed by lines indented deeper than it
// (plus its closing bracket line, when there is one), which covers Duet's
// calls, brace languages and indentation languages alike. Folds are kept as
// the set of folded start lines; where each one ends is worked out from the
// text whenever it's needed, so edits inside a block never leave it stale.

func indentWidth(l []rune) int {
	w := 0
	for _, r := range l {
		switch r {
		case ' ':
			w++
		case '\t':
			w += tabWidth - w%tabWidth
		default:
			return w
		}
	}
	return w
}

func isBlank(l []rune) bool {
	for _, r := range l {
		if r != ' ' && r != '\t' && r != '\r' {
			return false
		}
	}
	return true
}

// foldable says, cheaply, whether line i starts a block: the next line with
// text is indented deeper. (foldEnd does the full scan, only when folding.)
func (e *Editor) foldable(i int) bool {
	if isBlank(e.lines[i]) {
		return false
	}
	for j := i + 1; j < len(e.lines) && j < i+50; j++ {
		if !isBlank(e.lines[j]) {
			return indentWidth(e.lines[j]) > indentWidth(e.lines[i])
		}
	}
	return false
}

// foldEnd is the last line a fold starting at line i hides, if i starts a block.
func (e *Editor) foldEnd(i int) (int, bool) {
	if i < 0 || i >= len(e.lines) || isBlank(e.lines[i]) {
		return 0, false
	}
	base := indentWidth(e.lines[i])
	end := i
	for j := i + 1; j < len(e.lines); j++ {
		if isBlank(e.lines[j]) {
			continue
		}
		if indentWidth(e.lines[j]) <= base {
			// A closing line at the same depth (")", "}", "],") goes with the block.
			if t := strings.TrimSpace(string(e.lines[j])); end > i && t != "" && strings.ContainsRune(")]}", rune(t[0])) {
				end = j
			}
			break
		}
		end = j
	}
	if end == i {
		return 0, false
	}
	return end, true
}

// foldSpans maps each folded line to the last line it hides.
func (e *Editor) foldSpans() map[int]int {
	spans := map[int]int{}
	for s := range e.folds {
		if end, ok := e.foldEnd(s); ok {
			spans[s] = end
		} else {
			delete(e.folds, s) // no longer a block
		}
	}
	return spans
}

// hiddenBy is the outermost folded line hiding line, or -1.
func hiddenBy(spans map[int]int, line int) int {
	best := -1
	for s, end := range spans {
		if s < line && line <= end && (best < 0 || s < best) {
			best = s
		}
	}
	return best
}

// step moves d visible lines from line (folded blocks count as one).
func (e *Editor) step(line, d int) int {
	return stepSpans(e.foldSpans(), len(e.lines), line, d)
}

// visibleCount counts the visible lines from a up to b, stopping at limit.
func visibleCount(spans map[int]int, a, b, limit int) int {
	n := 0
	for l := a; l < b && n < limit; n++ {
		next := stepSpans(spans, b+1, l, 1)
		if next == l {
			break
		}
		l = next
	}
	return n
}

func stepSpans(spans map[int]int, total, line, d int) int {
	if h := hiddenBy(spans, line); h >= 0 {
		line = h
	}
	for ; d > 0 && line < total-1; d-- {
		next := line + 1
		if end, ok := spans[line]; ok {
			next = end + 1
		}
		for next < total {
			h := hiddenBy(spans, next)
			if h < 0 {
				break
			}
			next = spans[h] + 1
		}
		if next >= total {
			break
		}
		line = next
	}
	for ; d < 0 && line > 0; d++ {
		line--
		if h := hiddenBy(spans, line); h >= 0 {
			line = h
		}
	}
	return line
}

// visibleBetween counts the visible lines from a up to (not including) b.
func (e *Editor) visibleBetween(a, b int) int {
	n := 0
	for l := a; l < b; {
		n++
		next := e.step(l, 1)
		if next == l {
			break
		}
		l = next
	}
	return n
}

// reveal unfolds whatever hides line.
func (e *Editor) reveal(line int) {
	for {
		h := hiddenBy(e.foldSpans(), line)
		if h < 0 {
			return
		}
		delete(e.folds, h)
	}
}

// ToggleFold folds or unfolds the block at the cursor: the cursor's line if
// it starts one, otherwise the innermost block around it.
func (e *Editor) ToggleFold() {
	if e.folds == nil {
		e.folds = map[int]bool{}
	}
	if e.folds[e.row] {
		delete(e.folds, e.row)
		return
	}
	if _, ok := e.foldEnd(e.row); ok {
		e.folds[e.row] = true
		return
	}
	for s := e.row - 1; s >= 0; s-- {
		if end, ok := e.foldEnd(s); ok && end >= e.row {
			e.folds[s] = true
			e.Goto(s, len(leadingSpace(e.lines[s])))
			return
		}
	}
	e.message = "nothing to fold here"
}

// FoldAll folds every block below the top level; UnfoldAll opens them all.
func (e *Editor) FoldAll() {
	e.folds = map[int]bool{}
	for i := range e.lines {
		if _, ok := e.foldEnd(i); ok && indentWidth(e.lines[i]) > 0 {
			e.folds[i] = true
		}
	}
	// Folding the outermost blocks would leave almost nothing on screen.
	if len(e.folds) == 0 {
		for i := range e.lines {
			if _, ok := e.foldEnd(i); ok {
				e.folds[i] = true
			}
		}
	}
	// A cursor inside a folded block moves up to the block's line.
	if h := hiddenBy(e.foldSpans(), e.row); h >= 0 {
		e.row, e.col = h, len(leadingSpace(e.lines[h]))
		e.want = e.visCol()
	}
	e.message = "folded · F9 unfolds all"
}

func (e *Editor) UnfoldAll() {
	e.folds = nil
	e.message = "unfolded"
}

// shiftFolds keeps folds on their lines after an edit at row added or
// removed delta lines.
func (e *Editor) shiftFolds(row, delta int) {
	if len(e.folds) == 0 || delta == 0 {
		return
	}
	moved := map[int]bool{}
	for s := range e.folds {
		switch {
		case s < row:
			moved[s] = true
		case s > row:
			if s+delta > row {
				moved[s+delta] = true
			}
		}
	}
	e.folds = moved
}
