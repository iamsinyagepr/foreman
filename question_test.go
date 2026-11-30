package main

import (
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const askQuestions = `{"type":"control_request","request_id":"q-1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[` +
	`{"question":"Which database should we use?","header":"Database","multiSelect":false,"options":[{"label":"Postgres","description":"what the rest of the stack uses"},{"label":"SQLite","description":"one file"}]},` +
	`{"question":"Which pages need it?","header":"Pages","multiSelect":true,"options":[{"label":"Home","description":""},{"label":"Cart","description":""},{"label":"Checkout","description":""}]}` +
	`]}}}`

func questionTab(t *testing.T) (*model, *Agent, *bufCloser) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	m := newModel(config{startDir: t.TempDir(), fresh: true})
	m.send = func(tea.Msg) {}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a := m.cur()
	a.Phase, a.Status = phaseBuild, stRunning
	in := &bufCloser{}
	a.stdin = in
	return m, a, in
}

func qkey(m *model, k string) {
	switch k {
	case "enter":
		m.onKey(tea.KeyMsg{Type: tea.KeyEnter})
	case "esc":
		m.onKey(tea.KeyMsg{Type: tea.KeyEsc})
	case "down":
		m.onKey(tea.KeyMsg{Type: tea.KeyDown})
	case " ":
		m.onKey(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	default:
		m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
	}
}

func answers(t *testing.T, in *bufCloser) map[string]any {
	t.Helper()
	r := lastResponse(t, in)
	if r["behavior"] != "allow" {
		t.Fatalf("not allowed: %v", r)
	}
	ui, _ := r["updatedInput"].(map[string]any)
	ans, _ := ui["answers"].(map[string]any)
	if ui["questions"] == nil || ans == nil {
		t.Fatalf("no answers in %v", r)
	}
	return ans
}

func TestQuestionCard(t *testing.T) {
	m, a, in := questionTab(t)
	feed(t, m, a, askQuestions)
	out := ansi.Strip(m.View())
	for _, want := range []string{"Question", "Database", "Which database should we use?", "Postgres · what the rest", "SQLite · one file", "type your own answer", "esc  skip", "1 of 2", "waiting for your answer"} {
		if !strings.Contains(out, want) {
			t.Errorf("card missing %q\n%s", want, out)
		}
	}
	qkey(m, "2") // SQLite
	if in.Len() != 0 || !strings.Contains(ansi.Strip(m.View()), "Which pages need it?") {
		t.Fatal("should move on to the second question before answering")
	}
	qkey(m, "1")
	qkey(m, "3")
	qkey(m, "enter")
	ans := answers(t, in)
	if ans["Which database should we use?"] != "SQLite" || ans["Which pages need it?"] != "Home, Checkout" || len(a.Asks) != 0 {
		t.Fatalf("answers: %v", ans)
	}

	// Typing an answer of your own; whatever was in the box comes back.
	feed(t, m, a, strings.Replace(askQuestions, "q-1", "q-2", 1))
	m.input.SetValue("half-written message")
	qkey(m, "o")
	if !a.question().typing || !strings.Contains(ansi.Strip(m.View()), "esc back to the options") || m.input.Value() != "" {
		t.Fatalf("not typing:\n%s", ansi.Strip(m.View()))
	}
	for _, r := range "MySQL 8" {
		qkey(m, string(r))
	}
	qkey(m, "enter")
	if m.input.Value() != "half-written message" {
		t.Fatalf("draft lost: %q", m.input.Value())
	}
	qkey(m, "down")
	qkey(m, " ")
	qkey(m, "enter")
	ans = answers(t, in)
	if ans["Which database should we use?"] != "MySQL 8" || ans["Which pages need it?"] != "Cart" {
		t.Fatalf("answers: %v", ans)
	}

	// esc skips; the agent carries on.
	feed(t, m, a, strings.Replace(askQuestions, "q-1", "q-3", 1))
	qkey(m, "esc")
	if r := lastResponse(t, in); r["behavior"] != "deny" || len(a.Asks) != 0 || a.Status != stRunning {
		t.Fatalf("skip: %v asks=%d", r, len(a.Asks))
	}

	// Clicking an option answers it.
	feed(t, m, a, strings.Replace(askQuestions, "q-1", "q-4", 1))
	y := -1
	for i, l := range strings.Split(ansi.Strip(m.View()), "\n") {
		if strings.Contains(l, "Postgres ·") {
			y = i
		}
	}
	clickText(t, m, y, "Postgres")
	if s := a.question(); s == nil || s.idx != 1 || s.answers["Which database should we use?"] != "Postgres" {
		t.Fatalf("click didn't answer: %+v", s)
	}
}
