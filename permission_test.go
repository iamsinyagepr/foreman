package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type bufCloser struct{ bytes.Buffer }

func (*bufCloser) Close() error { return nil }

// A can_use_tool request captured from claude 2.1.x with --permission-prompt-tool stdio.
const askBash = `{"type":"control_request","request_id":"req-1","request":{"subtype":"can_use_tool","tool_name":"Bash","display_name":"Bash","input":{"command":"go test ./...","description":"Run the tests"},"description":"Run the tests","permission_suggestions":[{"type":"addRules","rules":[{"toolName":"Bash","ruleContent":"go test *"}],"behavior":"allow","destination":"localSettings"}],"tool_use_id":"toolu_1"}}`

func feed(t *testing.T, m *model, a *Agent, line string) {
	t.Helper()
	var ev rawEvent
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		t.Fatal(err)
	}
	m.Update(agentEventMsg{agent: a, gen: a.gen, ev: ev})
}

// lastResponse is the last control_response written to the turn's input.
func lastResponse(t *testing.T, in *bufCloser) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(in.String()), "\n")
	var v struct {
		Type     string `json:"type"`
		Response struct {
			RequestID string         `json:"request_id"`
			Response  map[string]any `json:"response"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &v); err != nil || v.Type != "control_response" {
		t.Fatalf("not a control_response: %q (%v)", lines[len(lines)-1], err)
	}
	return v.Response.Response
}

func TestPermissionCard(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	m := newModel(config{startDir: t.TempDir(), fresh: true})
	m.send = func(tea.Msg) {}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 32})
	a := m.cur()
	a.Phase, a.Status = phaseBuild, stRunning
	in := &bufCloser{}
	a.stdin = in

	feed(t, m, a, askBash)
	out := ansi.Strip(m.View())
	for _, want := range []string{"Permission", "Bash wants to run", "go test ./...", "allow once", "always allow Bash(go test *)", "deny and stop"} {
		if !strings.Contains(out, want) {
			t.Errorf("card missing %q\n%s", want, out)
		}
	}
	if in.Len() != 0 {
		t.Fatalf("answered before the user did: %q", in.String())
	}

	m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	r := lastResponse(t, in)
	if r["behavior"] != "allow" || r["updatedPermissions"] == nil || r["updatedInput"] == nil {
		t.Fatalf("always: %v", r)
	}
	if len(a.Asks) != 0 || strings.Contains(ansi.Strip(m.View()), "allow once") {
		t.Fatal("card still showing after the answer")
	}

	feed(t, m, a, strings.Replace(askBash, "req-1", "req-2", 1))
	m.onKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if r := lastResponse(t, in); r["behavior"] != "deny" {
		t.Fatalf("deny: %v", r)
	}

	// Leaving plan mode is answered by foreman, with no card.
	feed(t, m, a, `{"type":"control_request","request_id":"req-3","request":{"subtype":"can_use_tool","tool_name":"ExitPlanMode","input":{"plan":"- [ ] a\n- [ ] b"}}}`)
	if r := lastResponse(t, in); r["behavior"] != "deny" || len(a.Asks) != 0 {
		t.Fatalf("ExitPlanMode: %v asks=%d", r, len(a.Asks))
	}

	// A denial the user chose gets no "change /mode" hint.
	feed(t, m, a, `{"type":"result","subtype":"success","permission_denials":[{"tool_name":"Bash"}]}`)
	for _, l := range a.Lines {
		if strings.Contains(l.Text, "permission denied for Bash") {
			t.Fatalf("hint for a tool the user denied: %q", l.Text)
		}
	}
}

func TestTurnArgsUsePromptTool(t *testing.T) {
	a := newAgent("x", ".", "", "acceptEdits")
	if !hasArgs(a.args(false), "--permission-prompt-tool", "stdio") || !hasArgs(a.args(false), "--input-format", "stream-json") {
		t.Fatalf("args %v", a.args(false))
	}
}
