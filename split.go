package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Parallel workers. Once a plan is ready, /parallel asks the tab's agent to
// group it into tasks that don't touch the same code. Each task runs in a
// worker tab of its own, in its own git worktree made from a snapshot of
// the folder (uncommitted and untracked files included), so a worker's
// half-finished edits never break another one's build. Workers report back
// to the main tab as they finish; once all have, their changes are merged
// into the real folder (merge.go). Sections two workers both changed are
// locked: the main tab shows both versions and the user picks.
//
//	/parallel [n]     split the plan into up to n workers (default 4)
//	/merge            merge now, stopping workers that are still going
//	/parallel cancel  stop the workers and delete their copies

const defaultWorkers = 4

// splitTask is one worker's share, as the agent proposed it.
type splitTask struct {
	Title  string   `json:"title"`
	Files  []string `json:"files"`
	Prompt string   `json:"prompt"`
}

// splitWorker is one worker, kept on the main tab so a closed worker tab
// can still be merged.
type splitWorker struct {
	ID       string    `json:"id"`
	N        int       `json:"n"`
	Task     splitTask `json:"task"`
	Worktree string    `json:"worktree"`
	Done     bool      `json:"done,omitempty"`
	Failed   bool      `json:"failed,omitempty"`
	Report   string    `json:"report,omitempty"`
}

// splitRun is a split in progress, on the main tab.
type splitRun struct {
	Root    string            `json:"root"` // the repo's top folder
	Rel     string            `json:"rel"`  // the main tab's folder, inside Root
	Base    string            `json:"base"` // the snapshot commit every worktree starts from
	Workers []*splitWorker    `json:"workers"`
	Locks   map[string]string `json:"locks,omitempty"` // repo path -> ID of the worker that edited it first
	warned  map[string]bool
	merge   *mergeRun // while picks are waiting (merge.go)
}

func (s *splitRun) worker(id string) *splitWorker {
	for _, w := range s.Workers {
		if w.ID == id {
			return w
		}
	}
	return nil
}

func (s *splitRun) pending() int {
	n := 0
	for _, w := range s.Workers {
		if !w.Done {
			n++
		}
	}
	return n
}

func (w *splitWorker) label() string {
	if w.Task.Title == "" {
		return fmt.Sprintf("worker %d", w.N)
	}
	return fmt.Sprintf("worker %d (%s)", w.N, w.Task.Title)
}

const splitPrompt = "Split the approved plan into at most %d tasks that separate agents can carry out at the same time, " +
	"each in its own copy of this repository. Tasks must not change the same code: steps that touch the same " +
	"functions or depend on each other belong in one task. Fewer tasks is fine; one task is fine if nothing can run in parallel. " +
	"Each agent starts with none of this conversation, so each prompt must say everything it needs: what to change, where, and how to check it. " +
	"Don't change any files now. Reply with only this block:\n" +
	"```foreman-split\n[{\"title\": \"short name\", \"files\": [\"repo/relative/paths it will change\"], \"prompt\": \"full instructions\"}]\n```"

const workerPrompt = "You are worker %d of %d, running in parallel with the others, each in its own copy of the repository. " +
	"Your folder is %s: make every change there, and don't commit. %s%s" +
	"When you're done, end with a short summary of what you changed and anything left undone.\n\nYour task: %s\n\n%s"

const reviewPrompt = "The parallel workers have finished and their changes are merged into this folder. Their reports:\n\n%s\n\n" +
	"Check that the combined change fits together: build it, run the tests, and fix anything the workers' changes broke between them."

// git runs git in dir and returns its output, trimmed.
func git(dir string, env []string, stdin []byte, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	hideWindow(cmd)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return strings.TrimRight(out.String(), "\r\n"), fmt.Errorf("git %s: %s", args[0], msg)
	}
	return strings.TrimRight(out.String(), "\r\n"), nil
}

// gitRoot is the top folder of the repo dir is in, or "".
func gitRoot(dir string) string {
	r, err := git(dir, nil, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return ""
	}
	return filepath.Clean(r)
}

// gitIdent lets snapshot commits be made where no git identity is set.
var gitIdent = []string{"GIT_AUTHOR_NAME=foreman", "GIT_AUTHOR_EMAIL=foreman@localhost",
	"GIT_COMMITTER_NAME=foreman", "GIT_COMMITTER_EMAIL=foreman@localhost"}

// snapshotRepo commits the folder as it is now, uncommitted edits and untracked
// (not ignored) files included, without touching the user's index, branch
// or files: the commit is only referenced by the worktrees made from it.
func snapshotRepo(root string) (string, error) {
	tmp, err := os.MkdirTemp("", "foreman-index")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	env := append([]string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}, gitIdent...)
	head, herr := git(root, nil, nil, "rev-parse", "--verify", "-q", "HEAD")
	if herr == nil {
		if _, err := git(root, env, nil, "read-tree", "HEAD"); err != nil {
			return "", err
		}
	}
	if _, err := git(root, env, nil, "add", "-A"); err != nil {
		return "", err
	}
	tree, err := git(root, env, nil, "write-tree")
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", tree, "-m", "foreman split snapshot"}
	if herr == nil {
		args = append(args, "-p", head)
	}
	return git(root, env, nil, args...)
}

var splitBlock = regexp.MustCompile("(?s)```(?:foreman-split|json)?\\s*\\n(.*?)```")

// parseSplit reads the tasks out of the agent's reply.
func parseSplit(text string) ([]splitTask, error) {
	body := strings.TrimSpace(text)
	if m := splitBlock.FindAllStringSubmatch(text, -1); m != nil {
		body = m[len(m)-1][1]
	}
	if i, j := strings.Index(body, "["), strings.LastIndex(body, "]"); i >= 0 && j > i {
		body = body[i : j+1]
	}
	var tasks []splitTask
	if err := json.Unmarshal([]byte(body), &tasks); err != nil {
		return nil, fmt.Errorf("couldn't read the tasks: %w", err)
	}
	var out []splitTask
	for _, t := range tasks {
		if strings.TrimSpace(t.Prompt) != "" {
			t.Title = strings.TrimSpace(t.Title)
			out = append(out, t)
		}
	}
	return out, nil
}

// splitCmd is /parallel [n|cancel].
func (m *model) splitCmd(a *Agent, arg string) {
	if arg == "off" || arg == "on" {
		m.noAutoSplit = arg == "off"
		if m.noAutoSplit {
			m.note("parallel offers off · /parallel still splits when you ask (/parallel on brings the offers back)")
		} else {
			m.note("parallel offers on · tasks with independent parts get a card offering parallel workers")
		}
		m.save()
		return
	}
	if arg == "cancel" {
		if a.Split == nil {
			m.note("no split is running in this tab")
			return
		}
		if a.busy != "" {
			m.note(a.busy)
			return
		}
		m.later = m.cancelSplit(a)
		return
	}
	switch {
	case a.Parent != "":
		m.note("this is a worker: split from the main tab")
		return
	case a.Split != nil:
		m.note("this tab's workers are still out: /merge merges them now, /parallel cancel drops them")
		return
	case a.busy != "":
		m.note(a.busy)
		return
	case a.running():
		m.note("wait for the turn to finish, then /parallel")
		return
	case a.SessionID == "":
		m.note("nothing to split yet: describe the task and let the plan finish first")
		return
	case gitRoot(a.Cwd) == "":
		m.note("/parallel needs a git repo (each worker gets a worktree): run git init here first")
		return
	}
	n := defaultWorkers
	if arg != "" {
		v, err := strconv.Atoi(arg)
		if err != nil || v < 2 || v > 8 {
			m.note("/parallel takes a number of workers from 2 to 8")
			return
		}
		n = v
	}
	a.splitting, a.splitWas = true, a.planReady
	a.add(Line{Kind: "info", Text: fmt.Sprintf("splitting the plan into up to %d parallel workers…", n)})
	m.later = m.run(a, fmt.Sprintf(splitPrompt, n), false)
}

// git is slow enough on Windows (a tenth of a second a call, often more)
// that making worktrees or merging would freeze the screen, so that work
// runs off the UI goroutine: work does the git part, touching nothing the
// screen reads, and returns what to do with the result back on the UI side.
type bgDoneMsg struct{ apply func() tea.Cmd }

var runBackground = func(work func() func() tea.Cmd) tea.Cmd {
	return func() tea.Msg { return bgDoneMsg{work()} }
}

// afterSplitTurn reads the tasks once the split turn ends and starts them,
// or, for a split check, offers them (or just runs the message).
func (m *model) afterSplitTurn(a *Agent) tea.Cmd {
	if text := a.splitCheck; text != "" {
		a.splitCheck = ""
		tasks := turnTasks(a)
		tidySplitReply(a)
		if tasks == nil {
			a.add(Line{Kind: "info", Text: "one piece of work · running it here"})
			return m.runNow(a, text, false)
		}
		a.add(Line{Kind: "info", Text: fmt.Sprintf("%d parts can run at the same time · p runs them in parallel workers, enter does it all here", len(tasks))})
		m.offerSplit(a, tasks, text)
		return nil
	}
	last := ""
	for i := len(a.Lines) - 1; i >= 0; i-- {
		if l := a.Lines[i]; l.Kind == "ai" && !l.Sub {
			last = l.Text
			break
		}
		if a.Lines[i].Kind == "you" {
			break
		}
	}
	tasks, err := parseSplit(last)
	if err != nil || len(tasks) < 2 {
		why := "the plan has no steps that can run in parallel"
		if err != nil {
			why = err.Error()
		}
		a.planReady = a.splitWas
		a.add(Line{Kind: "info", Text: why + " · enter implements it in this tab"})
		return nil
	}
	return m.startSplit(a, tasks)
}

func worktreeDir(a *Agent, n int) string {
	return filepath.Join(dataDir(), "worktrees", fmt.Sprintf("%s-%d", a.ID, n))
}

// startSplit makes a worktree for each task, then a worker tab, and starts them.
func (m *model) startSplit(a *Agent, tasks []splitTask) tea.Cmd {
	a.busy = "making a worktree for each worker…"
	a.add(Line{Kind: "info", Text: a.busy})
	cwd, dirs := a.Cwd, make([]string, len(tasks))
	for i := range tasks {
		dirs[i] = worktreeDir(a, i+1)
	}
	return runBackground(func() func() tea.Cmd {
		s, err := prepareSplit(cwd, dirs, tasks)
		return func() tea.Cmd {
			a.busy = ""
			if err != nil {
				a.planReady = a.splitWas
				a.add(Line{Kind: "err", Text: "couldn't split: " + err.Error()})
				return nil
			}
			m.launchWorkers(a, s)
			return nil
		}
	})
}

// prepareSplit snapshots the folder and makes the worktrees (no UI state).
func prepareSplit(cwd string, dirs []string, tasks []splitTask) (*splitRun, error) {
	root := gitRoot(cwd)
	if root == "" {
		return nil, fmt.Errorf("%s isn't in a git repo", cwd)
	}
	rel, err := filepath.Rel(root, cwd)
	if err != nil || strings.HasPrefix(rel, "..") {
		rel = "."
	}
	base, err := snapshotRepo(root)
	if err != nil {
		return nil, err
	}
	s := &splitRun{Root: root, Rel: rel, Base: base, Locks: map[string]string{}}
	for i, t := range tasks {
		dir := dirs[i]
		_, _ = git(root, nil, nil, "worktree", "remove", "--force", dir) // left over from a crash
		_ = os.RemoveAll(dir)
		if _, err := git(root, nil, nil, "worktree", "add", "--detach", dir, base); err != nil {
			s.removeWorktrees()
			return nil, err
		}
		s.Workers = append(s.Workers, &splitWorker{N: i + 1, Task: t, Worktree: dir})
	}
	return s, nil
}

// launchWorkers opens a worker tab for each worktree and starts it.
func (m *model) launchWorkers(a *Agent, s *splitRun) {
	rel := s.Rel
	a.Split = s
	a.planReady = false
	if a.Stage < 2 {
		a.Stage = 2
	}

	owned := map[string]int{}
	for _, w := range s.Workers {
		for _, f := range w.Task.Files {
			if _, ok := owned[f]; !ok {
				owned[f] = w.N
			}
		}
	}
	var started []*Agent
	for _, w := range s.Workers {
		name := fmt.Sprintf("%s·%d %s", a.Name, w.N, w.Task.Title)
		wa := newAgent(ansi.Truncate(name, 40, ""), filepath.Join(w.Worktree, rel), a.Model, a.Mode)
		wa.Effort, wa.Phase, wa.Stage = a.Effort, phaseBuild, 2
		wa.Parent, wa.Worker = a.ID, w.N
		w.ID = wa.ID
		m.addTab(wa)
		started = append(started, wa)

		mine := w.Task.Files
		var others []string
		for f, n := range owned {
			if n != w.N {
				others = append(others, fmt.Sprintf("%s (worker %d)", f, n))
			}
		}
		sort.Strings(others)
		own := ""
		if len(mine) > 0 {
			own = "You own: " + strings.Join(mine, ", ") + ". "
		}
		keep := ""
		if len(others) > 0 {
			keep = "Leave these to the other workers: " + strings.Join(others, ", ") + ". "
		}
		ctx := ""
		if len(a.Plan) > 0 {
			var steps []string
			for _, p := range a.Plan {
				steps = append(steps, "- "+p.Text)
			}
			ctx = "The whole plan, for context (other workers do the rest):\n" + strings.Join(steps, "\n")
		}
		prompt := fmt.Sprintf(workerPrompt, w.N, len(s.Workers), wa.Cwd, own, keep, w.Task.Prompt, ctx)
		wa.add(Line{Kind: "info", Text: fmt.Sprintf("worker %d of %d for %s · in %s", w.N, len(s.Workers), a.Name, wa.Cwd)})
		_ = m.runNow(wa, prompt, true)
	}
	a.add(Line{Kind: "info", Text: fmt.Sprintf("split into %d workers, each in its own worktree · they report back here and are merged when all are done (/merge to merge early, /parallel cancel to drop them)", len(s.Workers))})
	for _, w := range s.Workers {
		a.add(Line{Kind: "info", Text: fmt.Sprintf("  %d · %s · %s", w.N, orDefault(w.Task.Title, "task"), strings.Join(w.Task.Files, ", "))})
	}
	// Show the main tab beside its workers.
	m.setLayout(min(4, 1+len(started)))
	m.show(m.tabIndex(a))
	m.save()
}

// workerParent is the main tab of a worker, and its record there.
func (m *model) workerParent(a *Agent) (*Agent, *splitWorker) {
	if a.Parent == "" {
		return nil, nil
	}
	for _, t := range m.tabs {
		if t.ID == a.Parent && t.Split != nil {
			if w := t.Split.worker(a.ID); w != nil {
				return t, w
			}
		}
	}
	return nil, nil
}

// editTools are the tools whose file_path gets locked to the worker.
var editTools = map[string]bool{"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true}

// noteEdits records which worker edits which file, and tells the main tab
// as soon as a second worker edits a file another one holds.
func (m *model) noteEdits(a *Agent, ev rawEvent) {
	if ev.Type != "assistant" {
		return
	}
	p, w := m.workerParent(a)
	if p == nil {
		return
	}
	s := p.Split
	for _, b := range ev.blocks() {
		if b.Type != "tool_use" || !editTools[b.Name] {
			continue
		}
		var in struct {
			FilePath     string `json:"file_path"`
			NotebookPath string `json:"notebook_path"`
		}
		_ = json.Unmarshal(b.Input, &in)
		path := orDefault(in.FilePath, in.NotebookPath)
		if path == "" {
			continue
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(a.Cwd, path)
		}
		rel, err := filepath.Rel(w.Worktree, path)
		if err != nil || strings.HasPrefix(rel, "..") {
			if r2, err := filepath.Rel(s.Root, path); err == nil && !strings.HasPrefix(r2, "..") {
				p.add(Line{Kind: "err", Text: fmt.Sprintf("%s edited the main folder directly, not its copy: %s", w.label(), r2)})
			}
			continue
		}
		rel = filepath.ToSlash(rel)
		holder, ok := s.Locks[rel]
		if !ok {
			s.Locks[rel] = a.ID
			continue
		}
		if holder == a.ID || s.warned[rel+" "+a.ID] {
			continue
		}
		if s.warned == nil {
			s.warned = map[string]bool{}
		}
		s.warned[rel+" "+a.ID] = true
		if h := s.worker(holder); h != nil {
			p.add(Line{Kind: "info", Text: fmt.Sprintf("lock · %s is also editing %s (held by %s): if they change the same lines you'll choose at merge", w.label(), rel, h.label())})
		}
	}
}

// workerDone reports a finished worker's turn to its main tab, and merges
// once every worker is done.
func (m *model) workerDone(a *Agent) tea.Cmd {
	p, w := m.workerParent(a)
	if p == nil || a.running() || a.sleeping() || len(a.Queue) > 0 {
		return nil
	}
	report := ""
	for i := len(a.Lines) - 1; i >= 0; i-- {
		if l := a.Lines[i]; l.Kind == "ai" && !l.Sub {
			report = l.Text
			break
		}
	}
	w.Done, w.Failed = true, a.Status == stError
	w.Report = ansi.Truncate(report, 4000, "…")
	verdict := "done"
	if w.Failed {
		verdict = "failed"
	}
	first := strings.TrimSpace(strings.SplitN(report, "\n", 2)[0])
	p.add(Line{Kind: "info", Text: fmt.Sprintf("%s · %s — %s", w.label(), verdict, ansi.Truncate(first, 200, "…"))})
	if !m.visible(p) {
		p.Unread = true
	}
	if left := p.Split.pending(); left > 0 {
		m.note(fmt.Sprintf("%s %s · %d of %d workers still going", w.label(), verdict, left, len(p.Split.Workers)))
		return nil
	}
	return m.mergeSplit(p)
}

// mergeCmd is /merge: merge now, stopping workers that are still going.
func (m *model) mergeCmd(a *Agent) tea.Cmd {
	if p, _ := m.workerParent(a); p != nil {
		a = p
	}
	if a.Split == nil {
		m.note("no split to merge in this tab")
		return nil
	}
	if a.Split.merge != nil || a.busy != "" {
		m.note("already merging: answer the waiting picks")
		return nil
	}
	for _, w := range a.Split.Workers {
		if t := m.tabByID(w.ID); t != nil && t.running() {
			t.StopNote = "interrupted"
			t.Queue = nil
			t.kill()
		}
		w.Done = true
	}
	return m.mergeSplit(a)
}

// cancelSplit stops the workers and deletes their worktrees, merging nothing.
func (m *model) cancelSplit(a *Agent) tea.Cmd {
	s := a.Split
	for _, w := range s.Workers {
		if t := m.tabByID(w.ID); t != nil {
			if t.running() {
				t.StopNote = "interrupted"
				t.Queue = nil
				t.kill()
			}
			t.Parent, t.Cwd = "", a.Cwd
			t.add(Line{Kind: "info", Text: "the split was cancelled: this worker's changes were dropped"})
		}
	}
	a.Split = nil
	a.add(Line{Kind: "info", Text: "split cancelled · the workers' copies are deleted, nothing was merged"})
	m.save()
	return runBackground(func() func() tea.Cmd {
		s.removeWorktrees()
		return func() tea.Cmd { return nil }
	})
}

func (s *splitRun) removeWorktrees() {
	for _, w := range s.Workers {
		_, _ = git(s.Root, nil, nil, "worktree", "remove", "--force", w.Worktree)
		_ = os.RemoveAll(w.Worktree)
	}
	_, _ = git(s.Root, nil, nil, "worktree", "prune")
}

func (m *model) tabByID(id string) *Agent {
	for _, t := range m.tabs {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// workersCard is the main tab's sidebar card: each worker's state, and the
// files locked to a worker so far.
func (m *model) workersCard(a *Agent, inner int) string {
	s := a.Split
	var rows []string
	for _, w := range s.Workers {
		t := m.tabByID(w.ID)
		icon := gIdle
		switch {
		case w.Failed:
			icon = gFail
		case w.Done:
			icon = gDone
		case t != nil:
			icon = m.tabIcon(t)
		}
		rows = append(rows, sText.Render(ansi.Truncate(fmt.Sprintf("%s %d %s", icon, w.N, orDefault(w.Task.Title, "task")), inner, "…")))
	}
	if len(s.Locks) > 0 {
		rows = append(rows, "", sLabel.Render("locks"))
		paths := make([]string, 0, len(s.Locks))
		for p := range s.Locks {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for i, p := range paths {
			if i == 5 && len(paths) > 6 {
				rows = append(rows, sDim.Render(fmt.Sprintf("… %d more", len(paths)-i)))
				break
			}
			n := 0
			if w := s.worker(s.Locks[p]); w != nil {
				n = w.N
			}
			rows = append(rows, sDim.Render(fmt.Sprintf("%d ", n))+sText.Render(shortPath(p, inner-2)))
		}
	}
	title := sStrong.Render("Workers") + sDim.Render(fmt.Sprintf(" %d/%d done", len(s.Workers)-s.pending(), len(s.Workers)))
	return card(title, sDim.Render("/merge"), strings.Join(rows, "\n"), sidebarW, 0, cSteel)
}
