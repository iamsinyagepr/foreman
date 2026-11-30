package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Merging the workers back (see split.go). Each file a worker changed is
// folded into the real folder one worker at a time with git merge-file,
// against the snapshot every worker started from:
//
//   - a file only one worker changed (and the user didn't) is taken as is;
//   - changes to different parts of a file combine on their own;
//   - a section two of them changed differently is locked: the main tab
//     shows both versions on a card and nothing is written until the user
//     picks one (1 or 2), both (b), or both with markers to edit (e).
//
// The pick then owns the section: a later worker that changed it too gets
// a card against the version that was picked, never a silent overwrite.

// version is a file's content, or its absence.
type version struct {
	data []byte
	ok   bool
}

func (v version) same(o version) bool { return v.ok == o.ok && bytes.Equal(v.data, o.data) }

func (v version) binary() bool { return v.ok && bytes.IndexByte(v.data, 0) >= 0 }

// segment is a run of merged text, or a section waiting for a pick.
type segment struct {
	text     []byte
	conflict bool
	whole    bool // the whole file: a deletion or a binary file
	a, b     version
	la, lb   string // who wrote each side
	choice   string // "a", "b", "both", "edit"; "" while waiting
}

type workerVersion struct {
	label string
	v     version
}

// mergeFile is one file being merged.
type mergeFile struct {
	path   string // repo-relative, slashes
	disk   version
	base   version
	cur    version
	owners []string        // who the content so far comes from
	queue  []workerVersion // the workers still to fold in
	segs   []segment       // the fold in progress, when it hit a conflict
	label  string          // the worker being folded
	edit   bool            // written with markers: open it for the user
}

type mergeRun struct {
	files   []*mergeFile
	picks   int
	written []string
}

// mergePick is the section the card shows.
type mergePick struct {
	file *mergeFile
	i    int
}

func (r *mergeRun) next() *mergePick {
	for _, f := range r.files {
		for i, s := range f.segs {
			if s.conflict && s.choice == "" {
				return &mergePick{f, i}
			}
		}
	}
	return nil
}

// pick is the section waiting on this tab, if any.
// While git works in the background (a.busy) the merge's files are being
// changed off the UI goroutine, so nothing on screen may look at them.
func (a *Agent) pick() *mergePick {
	if a.Split == nil || a.Split.merge == nil || a.busy != "" {
		return nil
	}
	return a.Split.merge.next()
}

// mergeSplit starts merging the workers of the main tab a.
func (m *model) mergeSplit(a *Agent) tea.Cmd {
	s := a.Split
	a.busy = "merging the workers…"
	a.add(Line{Kind: "info", Text: a.busy})
	return runBackground(func() func() tea.Cmd {
		run, err := s.collect()
		bad := ""
		if err == nil {
			for _, f := range run.files {
				if err = f.advance(s.Root); err != nil {
					bad = " on " + f.path
					break
				}
			}
		}
		return func() tea.Cmd {
			a.busy = ""
			if err != nil {
				a.add(Line{Kind: "err", Text: "merge failed" + bad + ": " + err.Error() + " · /merge tries again, /parallel cancel drops the workers"})
				return nil
			}
			s.merge = run
			if n := countPicks(run); n > 0 {
				a.add(Line{Kind: "info", Text: fmt.Sprintf("lock · %d section(s) were changed by more than one worker: pick a version for each", n)})
				if !m.visible(a) || m.cur() != a {
					a.Unread = true
					m.note(fmt.Sprintf("%s %s: workers changed the same code, pick a version · alt+%d", gAsk, a.Name, m.tabIndex(a)+1))
				}
			}
			return m.settle(a)
		}
	})
}

func countPicks(r *mergeRun) int {
	n := 0
	for _, f := range r.files {
		for _, s := range f.segs {
			if s.conflict && s.choice == "" {
				n++
			}
		}
	}
	return n
}

// collect lists what each worker changed, file by file.
func (s *splitRun) collect() (*mergeRun, error) {
	byPath := map[string]*mergeFile{}
	var order []string
	for _, w := range s.Workers {
		if _, err := os.Stat(w.Worktree); err != nil {
			continue // already gone
		}
		if _, err := git(w.Worktree, nil, nil, "add", "-A"); err != nil {
			return nil, err
		}
		out, err := git(w.Worktree, nil, nil, "diff", "--cached", "--no-renames", "--name-status", "-z", s.Base)
		if err != nil {
			return nil, err
		}
		parts := strings.Split(out, "\x00")
		for i := 0; i+1 < len(parts); i += 2 {
			status, path := parts[i], parts[i+1]
			if path == "" {
				continue
			}
			f := byPath[path]
			if f == nil {
				f = &mergeFile{path: path}
				f.base = blobVersion(s.Root, s.Base+":"+path)
				if f.disk, err = workVersion(s.Root, path); err != nil {
					return nil, err
				}
				f.cur = f.disk
				if !f.cur.same(f.base) {
					f.owners = []string{"your folder"}
				}
				byPath[path] = f
				order = append(order, path)
			}
			v := version{}
			if !strings.HasPrefix(status, "D") {
				v = blobVersion(w.Worktree, ":"+path) // as staged: line endings as git stores them
			}
			f.queue = append(f.queue, workerVersion{label: w.label(), v: v})
		}
	}
	sort.Strings(order)
	run := &mergeRun{}
	for _, p := range order {
		run.files = append(run.files, byPath[p])
	}
	return run, nil
}

// Everything is compared and merged as git stores it (after autocrlf and
// .gitattributes), so a worktree checked out with CRLF line endings doesn't
// differ from the folder on every line; files are converted back on writing.

func gitBytes(dir string, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	hideWindow(cmd)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %s", args[0], orDefault(strings.TrimSpace(errb.String()), err.Error()))
	}
	return out, nil
}

func blobVersion(dir, spec string) version {
	b, err := gitBytes(dir, nil, "cat-file", "blob", spec)
	if err != nil {
		return version{}
	}
	return version{data: b, ok: true}
}

// workVersion is a file in the folder as git would store it.
func workVersion(root, path string) (version, error) {
	abs := filepath.Join(root, filepath.FromSlash(path))
	if _, err := os.Stat(abs); err != nil {
		return version{}, nil
	}
	id, err := git(root, nil, nil, "hash-object", "-w", "--path="+path, abs)
	if err != nil {
		return version{}, err
	}
	return blobVersion(root, id), nil
}

// checkout is data as it should be written to path in the folder.
func checkout(root, path string, data []byte) ([]byte, error) {
	id, err := git(root, nil, data, "hash-object", "-w", "--stdin")
	if err != nil {
		return nil, err
	}
	return gitBytes(root, nil, "cat-file", "--filters", "--path="+path, id)
}

// advance folds workers into f until it is done or waits on a pick.
func (f *mergeFile) advance(root string) error {
	for {
		if f.segs != nil {
			if !f.resolved() {
				return nil
			}
			if w := f.segs[0]; len(f.segs) == 1 && w.whole && (w.choice == "a" || w.choice == "b") {
				f.cur = w.chosen()
			} else {
				f.cur = version{data: f.assemble(), ok: true}
			}
			f.owners = append(f.owners, f.label)
			f.segs = nil
		}
		if len(f.queue) == 0 {
			return nil
		}
		w := f.queue[0]
		f.queue = f.queue[1:]
		switch {
		case w.v.same(f.cur) || w.v.same(f.base):
			continue // nothing new from this worker
		case f.cur.same(f.base):
			f.cur, f.owners = w.v, []string{w.label}
			continue
		}
		f.label = w.label
		// Once two versions have met in this file, what's there is whatever
		// was kept: the earlier pick, for a section a pick already settled.
		ours := f.owners[0]
		if len(f.owners) > 1 {
			ours = "the earlier pick"
		}
		if !f.cur.ok || !w.v.ok || f.cur.binary() || w.v.binary() {
			f.segs = []segment{{conflict: true, whole: true, a: f.cur, b: w.v, la: ours, lb: w.label}}
			continue
		}
		segs, err := mergeText(root, f.cur.data, f.base.data, w.v.data, ours, w.label)
		if err != nil {
			return err
		}
		f.segs = segs
	}
}

func (f *mergeFile) resolved() bool {
	for _, s := range f.segs {
		if s.conflict && s.choice == "" {
			return false
		}
	}
	return true
}

func (s segment) chosen() version {
	switch s.choice {
	case "a":
		return s.a
	case "b":
		return s.b
	}
	return version{data: append(append([]byte{}, s.a.data...), s.b.data...), ok: true}
}

// assemble is the file with every section's pick in place.
func (f *mergeFile) assemble() []byte {
	var out []byte
	for _, s := range f.segs {
		switch {
		case !s.conflict:
			out = append(out, s.text...)
		case s.choice == "edit":
			out = append(out, "<<<<<<< "+s.la+"\n"...)
			out = append(out, s.a.data...)
			out = append(out, "=======\n"...)
			out = append(out, s.b.data...)
			out = append(out, ">>>>>>> "+s.lb+"\n"...)
		default:
			out = append(out, s.chosen().data...)
		}
	}
	return out
}

// markers are longer than git's default so a file's own "=======" lines
// aren't mistaken for them.
const markerSize = 17

// mergeText runs git merge-file on the three versions and splits the result
// into merged text and the sections that conflict.
func mergeText(root string, ours, base, theirs []byte, lo, lt string) ([]segment, error) {
	ids := make([]string, 3)
	for i, b := range [][]byte{ours, base, theirs} {
		id, err := git(root, nil, b, "hash-object", "-w", "--stdin")
		if err != nil {
			return nil, err
		}
		ids[i] = id
	}
	cmd := exec.Command("git", "merge-file", "-p", "--object-id", fmt.Sprintf("--marker-size=%d", markerSize),
		"-L", "ours", "-L", "base", "-L", "theirs", ids[0], ids[1], ids[2])
	cmd.Dir = root
	hideWindow(cmd)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.ExitCode() > 0 && ee.ExitCode() < 128) {
		return nil, fmt.Errorf("git merge-file: %s", orDefault(strings.TrimSpace(errb.String()), err.Error()))
	}
	start := strings.Repeat("<", markerSize) + " "
	mid := strings.Repeat("=", markerSize)
	end := strings.Repeat(">", markerSize) + " "
	var segs []segment
	var text, a, b []byte
	state := 0 // 0 text, 1 ours, 2 theirs
	for _, ln := range bytes.SplitAfter(out, []byte("\n")) {
		if len(ln) == 0 {
			continue
		}
		t := strings.TrimRight(string(ln), "\r\n")
		switch {
		case state == 0 && strings.HasPrefix(t, start):
			if len(text) > 0 {
				segs = append(segs, segment{text: text})
			}
			text, a, b, state = nil, nil, nil, 1
		case state == 1 && t == mid:
			state = 2
		case state == 2 && strings.HasPrefix(t, end):
			segs = append(segs, segment{conflict: true, a: version{data: a, ok: true}, b: version{data: b, ok: true}, la: lo, lb: lt})
			state = 0
		case state == 1:
			a = append(a, ln...)
		case state == 2:
			b = append(b, ln...)
		default:
			text = append(text, ln...)
		}
	}
	if len(text) > 0 || len(segs) == 0 {
		segs = append(segs, segment{text: text})
	}
	return segs, nil
}

// choosePick settles the waiting section, then carries the merge on.
func (m *model) choosePick(a *Agent, how string) tea.Cmd {
	pk := a.pick()
	if pk == nil {
		return nil
	}
	s := &pk.file.segs[pk.i]
	if s.whole && (how == "both" || how == "edit") && (!s.a.ok || !s.b.ok || s.a.binary() || s.b.binary()) {
		m.note("this one is a whole file: 1 or 2")
		return nil
	}
	s.choice = how
	a.Split.merge.picks++
	who := map[string]string{"a": s.la, "b": s.lb, "both": "both", "edit": "both, with markers to edit"}[how]
	a.add(Line{Kind: "info", Text: fmt.Sprintf("lock · %s line %d: kept %s", pk.file.path, pk.line(), who)})
	if how == "edit" {
		pk.file.edit = true
	}
	if !pk.file.resolved() {
		return nil // more sections of this file wait: no git needed yet
	}
	f, root := pk.file, a.Split.Root
	a.busy = "merging " + f.path + "…"
	return runBackground(func() func() tea.Cmd {
		err := f.advance(root)
		return func() tea.Cmd {
			a.busy = ""
			if err != nil {
				a.add(Line{Kind: "err", Text: "merge failed on " + f.path + ": " + err.Error() + " · /merge starts the merge again"})
				a.Split.merge = nil
				return nil
			}
			return m.settle(a)
		}
	})
}

// settle writes the files once no picks are left, then finishes.
func (m *model) settle(a *Agent) tea.Cmd {
	s := a.Split
	run := s.merge
	if run == nil || run.next() != nil {
		return nil
	}
	a.busy = "writing the merged files…"
	return runBackground(func() func() tea.Cmd {
		var failed, written []string
		for _, f := range run.files {
			if f.segs != nil || len(f.queue) > 0 || f.cur.same(f.disk) {
				continue
			}
			dst := filepath.Join(s.Root, filepath.FromSlash(f.path))
			var err error
			if f.cur.ok {
				var out []byte
				if out, err = checkout(s.Root, f.path, f.cur.data); err == nil {
					if err = os.MkdirAll(filepath.Dir(dst), 0o755); err == nil {
						err = os.WriteFile(dst, out, 0o644)
					}
				}
			} else {
				err = os.Remove(dst)
			}
			if err != nil {
				failed = append(failed, f.path+": "+err.Error())
				continue
			}
			f.disk = f.cur
			written = append(written, dst)
		}
		if len(failed) == 0 {
			s.removeWorktrees()
		}
		return func() tea.Cmd {
			a.busy = ""
			run.written = append(run.written, written...)
			for _, p := range written {
				m.reloadFile(p)
			}
			if len(failed) > 0 {
				a.add(Line{Kind: "err", Text: "couldn't write " + strings.Join(failed, "; ") + " · close whatever has them open, then /merge"})
				s.merge = nil
				return nil
			}
			m.finishSplit(a)
			return nil
		}
	})
}

// reloadFile refreshes an open file tab the merge just wrote, unless it has
// unsaved edits.
func (m *model) reloadFile(path string) {
	for _, t := range m.tabs {
		if t.isFile() && strings.EqualFold(filepath.Clean(t.Edit.Path), filepath.Clean(path)) && !t.Edit.dirty {
			if e, err := openEditor(t.Edit.Path); err == nil {
				t.Edit = e
				t.dirty = true
			}
		}
	}
}

// finishSplit tidies up after a merge (the worktrees are gone): the workers' tabs
// stay for their transcripts, and the main tab can check the result.
func (m *model) finishSplit(a *Agent) {
	s := a.Split
	run := s.merge
	var reports []string
	for _, w := range s.Workers {
		verdict := "done"
		if w.Failed {
			verdict = "failed"
		} else if w.Report == "" {
			verdict = "stopped"
		}
		reports = append(reports, fmt.Sprintf("## %s · %s\n%s", w.label(), verdict, orDefault(w.Report, "(no report)")))
		if t := m.tabByID(w.ID); t != nil {
			t.Parent, t.Cwd = "", a.Cwd
			t.Stage = len(stages) - 1
			t.add(Line{Kind: "info", Text: "merged into " + a.Cwd})
		}
	}
	a.Split = nil
	a.reviewNote = strings.Join(reports, "\n\n")
	a.reviewReady = true
	if a.Stage < 3 {
		a.Stage = 3
	}
	a.add(Line{Kind: "info", Text: fmt.Sprintf("merged %d workers · %d file(s) changed · %d pick(s) · enter: have this tab check the combined change",
		len(s.Workers), len(run.written), run.picks)})
	for _, f := range run.files {
		if f.edit {
			if err := m.openFile(filepath.Join(s.Root, filepath.FromSlash(f.path)), s.Root); err == nil {
				m.note("resolve the <<<<<<< markers in " + f.path)
			}
		}
	}
	m.save()
}

// line is where the section starts in the file as merged so far.
func (pk *mergePick) line() int {
	n := 1
	for _, s := range pk.file.segs[:pk.i] {
		if s.conflict {
			n += bytes.Count(s.chosen().data, []byte("\n"))
		} else {
			n += bytes.Count(s.text, []byte("\n"))
		}
	}
	return n
}

// ---- the pick card --------------------------------------------------------

func (m *model) pickCard(a *Agent) string {
	rows := m.pickRows(a)
	title := sWarn.Bold(true).Render(fmt.Sprintf("Lock · %d %s", m.tabIndex(a)+1, a.Name))
	foot := ""
	if n := countPicks(a.Split.merge); n > 1 {
		foot = sWarn.Render(fmt.Sprintf("%d more waiting", n-1))
	}
	return card(title, foot, strings.Join(rows, "\n"), m.w, len(rows)+2, cOffset)
}

func (m *model) pickRows(a *Agent) []string {
	pk := a.pick()
	s := pk.file.segs[pk.i]
	inner := m.w - 4
	room := max(2, min(maxAskDetail, (m.h-16)/2))
	where := pk.file.path
	if !s.whole {
		where += fmt.Sprintf(" line %d", pk.line())
	}
	rows := []string{sWarn.Bold(true).Render("⇄ "+where) + sText.Render(" was changed two ways") + sDim.Render(" · "+s.la+" vs "+s.lb)}
	side := func(k, who string, v version) {
		rows = append(rows, sKey.Render(k)+" "+sStrong.Render(who))
		var lines []string
		switch {
		case !v.ok:
			lines = []string{"(deletes the file)"}
		case v.binary():
			lines = []string{fmt.Sprintf("(binary, %d bytes)", len(v.data))}
		case len(v.data) == 0:
			lines = []string{"(removes these lines)"}
		default:
			lines = strings.Split(strings.TrimRight(strings.ReplaceAll(string(v.data), "\r\n", "\n"), "\n"), "\n")
		}
		for i, l := range lines {
			if i == room-1 && len(lines) > room {
				rows = append(rows, sDim.Render(fmt.Sprintf("    … %d more lines", len(lines)-i)))
				break
			}
			rows = append(rows, "    "+sText.Render(ansi.Truncate(strings.ReplaceAll(l, "\t", "  "), inner-4, "…")))
		}
	}
	side("1", s.la, s.a)
	side("2", s.lb, s.b)
	rows = append(rows, "")
	return append(rows, strings.Join(pickKeys(s), "  "))
}

type pickKey struct{ k, what, how string }

func pickChoices(s segment) []pickKey {
	keys := []pickKey{{"1", "keep " + ansi.Truncate(s.la, 30, "…"), "a"}, {"2", "keep " + ansi.Truncate(s.lb, 30, "…"), "b"}}
	if !s.whole || (s.a.ok && s.b.ok && !s.a.binary() && !s.b.binary()) {
		keys = append(keys, pickKey{"b", "both", "both"}, pickKey{"e", "both with markers, to edit", "edit"})
	}
	return keys
}

func pickKeys(s segment) []string {
	var out []string
	for _, k := range pickChoices(s) {
		out = append(out, keyHint(k.k, k.what))
	}
	return out
}

// pickZones makes the card's choices clickable; y is the card's top row.
func (m *model) pickZones(a *Agent, y int) {
	pk := a.pick()
	if pk == nil {
		return
	}
	s := pk.file.segs[pk.i]
	row := y + len(m.pickRows(a)) // the last row inside the border
	x := 2
	for _, k := range pickChoices(s) {
		w := lipgloss.Width(keyHint(k.k, k.what))
		how := k.how
		m.zone(row, x, w, m.w-2, func() tea.Cmd { return tea.Batch(m.choosePick(a, how), m.tick()) })
		x += w + 2
	}
}

// onPickKey handles a key while the pick card shows.
func (m *model) onPickKey(a *Agent, s string) (tea.Cmd, bool) {
	pk := a.pick()
	if pk == nil {
		return nil, false
	}
	for _, k := range pickChoices(pk.file.segs[pk.i]) {
		if s == k.k {
			return m.choosePick(a, k.how), true
		}
	}
	return nil, false
}
