package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestParseSplit(t *testing.T) {
	reply := "Here's the split:\n```foreman-split\n[{\"title\": \"header\", \"files\": [\"a.txt\"], \"prompt\": \"do a\"}," +
		"{\"title\": \"footer\", \"files\": [\"b.txt\"], \"prompt\": \"do b\"}, {\"title\": \"empty\", \"prompt\": \"\"}]\n```"
	tasks, err := parseSplit(reply)
	if err != nil || len(tasks) != 2 || tasks[1].Title != "footer" || tasks[0].Files[0] != "a.txt" {
		t.Fatalf("got %+v, %v", tasks, err)
	}
	if _, err := parseSplit("no json here"); err == nil {
		t.Fatal("a reply without tasks should fail")
	}
	if tasks, _ := parseSplit(`[{"title": "one", "prompt": "all of it"}]`); len(tasks) != 1 {
		t.Fatalf("bare JSON: %+v", tasks)
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git(dir, gitIdent, nil, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n") // git may check files out with CRLF
}

const tenLines = "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"

// splitRepo is a repo with a commit, an uncommitted edit and an untracked
// file, and a model whose tab has a plan for it. Turns don't run claude.
func splitRepo(t *testing.T) (*model, *Agent, string, *[]string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	os.Setenv("FOREMAN_HOME", t.TempDir())
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	writeFile(t, filepath.Join(repo, "a.txt"), tenLines)
	writeFile(t, filepath.Join(repo, "b.txt"), tenLines)
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-q", "-m", "init")
	writeFile(t, filepath.Join(repo, "a.txt"), strings.Replace(tenLines, "ten", "TEN (uncommitted)", 1))
	writeFile(t, filepath.Join(repo, "notes", "c.txt"), "untracked\n")

	var prompts []string
	was := startTurn
	startTurn = func(a *Agent, prompt string, _ bool, _ func(tea.Msg)) error {
		prompts = append(prompts, a.Name+": "+prompt)
		a.turnPhase = orDefault(a.Phase, phasePlan)
		a.Status = stRunning
		return nil
	}
	wasBg := runBackground
	runBackground = func(work func() func() tea.Cmd) tea.Cmd { return work()() } // git work in line
	t.Cleanup(func() { startTurn, runBackground = was, wasBg })

	m := newModel(config{startDir: repo, fresh: true})
	m.send = func(tea.Msg) {}
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 44})
	a := m.cur()
	a.Name, a.SessionID, a.Phase = "app", "sess", phaseBuild
	a.Plan = []PlanItem{{Text: "change a"}, {Text: "change b"}}
	return m, a, repo, &prompts
}

// finish ends a worker's turn with a report, as its process exiting would.
func finish(m *model, w *Agent, report string) {
	w.add(Line{Kind: "ai", Text: report})
	m.Update(agentDoneMsg{agent: w, gen: w.gen})
}

func TestSplitWorkersAndMerge(t *testing.T) {
	m, a, repo, prompts := splitRepo(t)

	// The split turn's reply starts the workers.
	m.splitCmd(a, "3")
	if !a.splitting || a.turnMode() != "plan" {
		t.Fatalf("the split turn should be read-only: splitting=%v mode=%s", a.splitting, a.turnMode())
	}
	a.add(Line{Kind: "ai", Text: "```foreman-split\n[" +
		`{"title": "top of b", "files": ["b.txt"], "prompt": "change b's first line"},` +
		`{"title": "end of b", "files": ["b.txt"], "prompt": "change b's last line"},` +
		`{"title": "a and b", "files": ["a.txt"], "prompt": "change a, and b's first line"}` + "]\n```"})
	a.Status = stRunning
	m.Update(agentDoneMsg{agent: a, gen: a.gen})
	if a.Split == nil || len(a.Split.Workers) != 3 {
		t.Fatalf("no split: %v", a.Lines[len(a.Lines)-1])
	}
	if len(m.tabs) != 4 || m.layoutN != 4 {
		t.Fatalf("tabs %d, panes %d", len(m.tabs), m.layoutN)
	}
	var ws []*Agent
	for _, w := range a.Split.Workers {
		wa := m.tabByID(w.ID)
		if wa == nil || wa.Parent != a.ID || wa.Phase != phaseBuild || wa.Mode != a.Mode || !wa.running() {
			t.Fatalf("worker %d: %+v", w.N, wa)
		}
		if wa.Cwd != w.Worktree {
			t.Fatalf("worker cwd %s, worktree %s", wa.Cwd, w.Worktree)
		}
		// The copy has the uncommitted edit and the untracked file.
		if !strings.Contains(readFile(t, filepath.Join(w.Worktree, "a.txt")), "TEN (uncommitted)") ||
			readFile(t, filepath.Join(w.Worktree, "notes", "c.txt")) != "untracked\n" {
			t.Fatalf("worktree %d isn't a snapshot of the folder", w.N)
		}
		ws = append(ws, wa)
	}
	if !strings.Contains(strings.Join(*prompts, "\n"), "You are worker 2 of 3") {
		t.Fatalf("prompts: %v", *prompts)
	}
	// The user's own folder is untouched by the split.
	if st := runGit(t, repo, "status", "--porcelain"); !strings.Contains(st, "a.txt") || !strings.Contains(st, "notes/") {
		t.Fatalf("status changed: %q", st)
	}

	// Their edits: 1 and 2 change different ends of b, 3 changes a and
	// the same line of b as worker 1. A worker's edit locks its file.
	wt := func(i int, f string) string { return filepath.Join(a.Split.Workers[i].Worktree, f) }
	writeFile(t, wt(0, "b.txt"), strings.Replace(tenLines, "one", "ONE by 1", 1))
	writeFile(t, wt(1, "b.txt"), strings.Replace(tenLines, "ten", "TEN by 2", 1))
	writeFile(t, wt(2, "b.txt"), strings.Replace(tenLines, "one", "ONE by 3", 1))
	writeFile(t, wt(2, "a.txt"), strings.Replace(strings.Replace(tenLines, "ten", "TEN (uncommitted)", 1), "two", "TWO by 3", 1))
	writeFile(t, wt(2, "new.txt"), "new\n")
	edit := func(w *Agent, path string) {
		var ev rawEvent
		line := `{"type": "assistant", "message": {"content": [{"type": "tool_use", "name": "Edit", "input": {"file_path": "` +
			filepath.ToSlash(path) + `", "old_string": "x", "new_string": "y"}}]}}`
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatal(err)
		}
		m.Update(agentEventMsg{agent: w, gen: w.gen, ev: ev})
	}
	edit(ws[0], wt(0, "b.txt"))
	edit(ws[2], wt(2, "b.txt"))
	if a.Split.Locks["b.txt"] != ws[0].ID || !strings.Contains(a.Lines[len(a.Lines)-1].Text, "also editing b.txt") {
		t.Fatalf("lock: %v / %q", a.Split.Locks, a.Lines[len(a.Lines)-1].Text)
	}

	// Meanwhile the user edits a.txt in their own folder.
	writeFile(t, filepath.Join(repo, "a.txt"), strings.Replace(strings.Replace(tenLines, "ten", "TEN (uncommitted)", 1), "five", "FIVE by you", 1))

	// Workers report back; nothing merges until the last one is in.
	finish(m, ws[0], "changed b's first line")
	finish(m, ws[1], "changed b's last line")
	if a.Split.merge != nil || !strings.Contains(a.Lines[len(a.Lines)-1].Text, "changed b's last line") {
		t.Fatalf("merged early, or no report: %q", a.Lines[len(a.Lines)-1].Text)
	}
	finish(m, ws[2], "changed a and b")

	// b's first line was changed two ways: the main tab asks.
	pk := a.pick()
	if pk == nil || pk.file.path != "b.txt" || pk.line() != 1 {
		t.Fatalf("pick: %+v", pk)
	}
	m.show(m.tabIndex(a))
	screen := ansi.Strip(m.View())
	if !strings.Contains(screen, "Lock") || !strings.Contains(screen, "ONE by 1") || !strings.Contains(screen, "ONE by 3") {
		t.Fatalf("no pick card:\n%s", screen)
	}
	// Nothing is written while a pick waits.
	if strings.Contains(readFile(t, filepath.Join(repo, "b.txt")), "by") {
		t.Fatal("b.txt written before the pick")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})

	if a.Split != nil || !a.reviewReady {
		t.Fatalf("merge didn't finish: %v", a.Lines[len(a.Lines)-1])
	}
	if got := readFile(t, filepath.Join(repo, "b.txt")); got != strings.Replace(strings.Replace(tenLines, "one", "ONE by 3", 1), "ten", "TEN by 2", 1) {
		t.Fatalf("b.txt:\n%s", got)
	}
	if got := readFile(t, filepath.Join(repo, "a.txt")); !strings.Contains(got, "TWO by 3") || !strings.Contains(got, "FIVE by you") {
		t.Fatalf("a.txt lost an edit:\n%s", got)
	}
	if readFile(t, filepath.Join(repo, "new.txt")) != "new\n" {
		t.Fatal("new file missing")
	}
	if wl := runGit(t, repo, "worktree", "list"); strings.Count(wl, "\n") != 0 {
		t.Fatalf("worktrees left: %s", wl)
	}
	for _, w := range ws {
		if w.Parent != "" || w.Cwd != a.Cwd {
			t.Fatalf("worker left pointing at its copy: %s", w.Cwd)
		}
	}
	// Enter on its own asks the main tab to check the combined change.
	*prompts = nil
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(*prompts) != 1 || !strings.Contains((*prompts)[0], "changed a and b") {
		t.Fatalf("review prompt: %v", *prompts)
	}
}

// A section that was picked is locked to that version: a third worker
// changing it again asks against the version that was kept.
func TestPickLocksSection(t *testing.T) {
	m, a, repo, _ := splitRepo(t)
	tasks := []splitTask{{Title: "x", Prompt: "x"}, {Title: "y", Prompt: "y"}, {Title: "z", Prompt: "z"}}
	m.startSplit(a, tasks)
	if a.Split == nil {
		t.Fatal(a.Lines[len(a.Lines)-1].Text)
	}
	for i, w := range a.Split.Workers {
		writeFile(t, filepath.Join(w.Worktree, "b.txt"), strings.Replace(tenLines, "three", "THREE by "+string(rune('1'+i)), 1))
	}
	for _, w := range a.Split.Workers {
		finish(m, m.tabByID(w.ID), "done")
	}
	m.show(m.tabIndex(a))
	if pk := a.pick(); pk == nil || pk.file.segs[pk.i].lb != "worker 2 (y)" {
		t.Fatalf("first pick: %+v", pk)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")}) // keep worker 1's
	pk := a.pick()
	if pk == nil {
		t.Fatal("worker 3 changed the picked section too: it should ask again")
	}
	if s := pk.file.segs[pk.i]; !strings.Contains(string(s.a.data), "THREE by 1") || !strings.Contains(string(s.b.data), "THREE by 3") {
		t.Fatalf("second pick should be against the kept version: %q vs %q", s.a.data, s.b.data)
	}
	// The card's choices can be clicked too: "both".
	rows := strings.Split(ansi.Strip(m.View()), "\n")
	clicked := false
	for y, r := range rows {
		if strings.Contains(r, "keep the earlier pick") && strings.Contains(r, " both ") {
			clickText(t, m, y, "both ")
			clicked = true
			break
		}
	}
	if !clicked {
		t.Fatalf("no choices row:\n%s", strings.Join(rows, "\n"))
	}
	if got := readFile(t, filepath.Join(repo, "b.txt")); !strings.Contains(got, "THREE by 1\nTHREE by 3\n") || strings.Contains(got, "by 2") {
		t.Fatalf("b.txt:\n%s", got)
	}
}

func TestSplitCancelAndNoRepo(t *testing.T) {
	m, a, repo, _ := splitRepo(t)
	m.startSplit(a, []splitTask{{Title: "x", Prompt: "x"}, {Title: "y", Prompt: "y"}})
	if a.Split == nil {
		t.Fatal(a.Lines[len(a.Lines)-1].Text)
	}
	dir := a.Split.Workers[0].Worktree
	writeFile(t, filepath.Join(dir, "b.txt"), "changed\n")
	m.splitCmd(a, "cancel")
	if a.Split != nil {
		t.Fatal("split still there")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("worktree not removed")
	}
	if readFile(t, filepath.Join(repo, "b.txt")) != tenLines {
		t.Fatal("cancel merged something")
	}

	plain := t.TempDir()
	b := newAgent("plain", plain, "", "acceptEdits")
	b.SessionID = "s"
	m.splitCmd(b, "")
	if b.splitting || !strings.Contains(m.flash, "git repo") {
		t.Fatalf("outside a repo: %q", m.flash)
	}
}
