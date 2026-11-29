package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func hasArgs(args []string, want ...string) bool {
	return strings.Contains(" "+strings.Join(args, " ")+" ", " "+strings.Join(want, " ")+" ")
}

func TestPlanFirstThenImplement(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	m := newModel(config{startDir: t.TempDir(), fresh: true})
	m.send = func(tea.Msg) {}
	a := m.cur()
	a.Mode = "acceptEdits"

	// A new task plans first: plan mode, at the tab's effort (medium by default).
	if a.Phase != phasePlan || !hasArgs(a.args(false), "--permission-mode", "plan") || !hasArgs(a.args(false), "--effort", "medium") {
		t.Fatalf("new tab: phase %q args %v", a.Phase, a.args(false))
	}

	// Claude finishes the plan in plan mode: ExitPlanMode carries it and is denied.
	a.turnPhase, a.Status = phasePlan, stRunning
	for _, raw := range []string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"x","name":"ExitPlanMode","input":{"plan":"- [ ] Add the page\n- [ ] Check it"}}]},"parent_tool_use_id":null}`,
		`{"type":"result","subtype":"success","permission_denials":[{"tool_name":"ExitPlanMode"}]}`,
	} {
		var ev rawEvent
		json.Unmarshal([]byte(raw), &ev)
		m.Update(agentEventMsg{agent: a, gen: a.gen, ev: ev})
	}
	for _, l := range a.Lines {
		if l.Kind == "err" {
			t.Fatalf("leaving plan mode shown as an error: %q", l.Text)
		}
	}
	if len(a.Plan) != 2 || !strings.Contains(a.Lines[0].Text, "Add the page") {
		t.Fatalf("plan not shown: %+v / %v", a.Lines, a.Plan)
	}
	m.Update(agentDoneMsg{agent: a, gen: a.gen})

	// Then it implements: the tab's own mode, medium effort.
	if a.Phase != phaseBuild || !a.planReady {
		t.Fatalf("after the plan: phase %q ready %v", a.Phase, a.planReady)
	}
	if !hasArgs(a.args(false), "--permission-mode", "acceptEdits") || !hasArgs(a.args(false), "--effort", "medium") {
		t.Fatalf("implementing args %v", a.args(false))
	}
	if last := a.Lines[len(a.Lines)-1]; !strings.Contains(last.Text, "plan ready") {
		t.Fatalf("no plan-ready note: %q", last.Text)
	}
	// A later turn in the same task doesn't plan again.
	a.turnPhase = phaseBuild
	m.Update(agentDoneMsg{agent: a, gen: a.gen})
	if a.Phase != phaseBuild {
		t.Fatal("an implementing turn went back to planning")
	}
	// /plan goes back to planning.
	m.command("/plan")
	if a.Phase != phasePlan || !hasArgs(a.args(false), "--effort", "medium") {
		t.Fatalf("/plan: phase %q", a.Phase)
	}
	// /effort sets it for planning and implementing alike, and steps
	// through the levels with no argument.
	m.command("/effort high")
	if !hasArgs(a.args(false), "--effort", "high") {
		t.Fatalf("/effort high: %v", a.args(false))
	}
	m.command("/effort")
	if a.Effort != "max" {
		t.Fatalf("/effort should step to max, got %q", a.Effort)
	}
	m.command("/effort nonsense")
	if a.Effort != "max" {
		t.Fatal("an unknown level should be refused")
	}
	if agentFromSaved(a.toSaved()).Effort != "max" {
		t.Fatal("effort not saved")
	}
	// alt+e and alt+m step the effort and model from the keyboard.
	m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e"), Alt: true})
	if a.Effort != "low" {
		t.Fatalf("alt+e should step max → low, got %q", a.Effort)
	}
	a.Model = ""
	m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m"), Alt: true})
	m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m"), Alt: true})
	if a.Model != "sonnet" {
		t.Fatalf("alt+m twice should reach sonnet, got %q", a.Model)
	}
	a.Model = "claude-opus-5-5" // a pinned version steps back to the start
	m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m"), Alt: true})
	if a.Model != "" {
		t.Fatalf("alt+m from a pinned id should go to default, got %q", a.Model)
	}
	if v := m.input.Value(); v != "" {
		t.Fatalf("the keys typed into the message box: %q", v)
	}
	m.flash = ""
	m.resize(160, 40)
	if v := m.View(); !strings.Contains(v, "/model") || !strings.Contains(v, "/mode") || !strings.Contains(v, "/effort") {
		t.Fatal("the status line should always show /model, /mode and /effort")
	}
	// It survives a restart.
	a.Phase = phaseBuild
	if agentFromSaved(a.toSaved()).Phase != phaseBuild {
		t.Fatal("phase not saved")
	}
}
