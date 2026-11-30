package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Permission cards. Each turn runs with --permission-prompt-tool stdio, so
// when a tool needs approval the CLI sends a can_use_tool control_request on
// stdout and waits for our control_response on stdin. The request waits on
// the tab (Agent.Asks) and the message box turns into a card:
//
//	y / enter  allow this once
//	a          always allow (the CLI's own suggestion: a rule saved to the
//	           project's .claude/settings.local.json, or a permission mode)
//	n          deny, and the agent carries on without it
//	esc        deny and stop the turn
//
// A turn is one process, so "for this session" would only last the turn;
// that's why the choices are once or always.

// permAsk is one can_use_tool request waiting for an answer.
type permAsk struct {
	ReqID       string
	Tool        string
	Desc        string
	Input       json.RawMessage
	Suggestions []json.RawMessage // permission_suggestions, sent back for "always"
	BlockedPath string
	Q           *questionState // AskUserQuestion: a question card instead
}

type ctrlRequest struct {
	Subtype     string            `json:"subtype"`
	ToolName    string            `json:"tool_name"`
	DisplayName string            `json:"display_name"`
	Description string            `json:"description"`
	Input       json.RawMessage   `json:"input"`
	Suggestions []json.RawMessage `json:"permission_suggestions"`
	BlockedPath string            `json:"blocked_path"`
	RequestID   string            `json:"request_id"` // control_cancel_request names the request here

	// elicitation: an MCP server asking the user for input (elicit.go)
	MCPServer string          `json:"mcp_server_name"`
	Message   string          `json:"message"`
	Mode      string          `json:"mode"`
	URL       string          `json:"url"`
	Schema    json.RawMessage `json:"requested_schema"`
	Order     []string        `json:"property_order"`
}

// autoAnswers are tools foreman answers itself instead of asking.
var autoAnswers = map[string]string{
	// Leaving plan mode just means the plan is written: foreman switches the
	// tab to implementing it once the turn ends.
	"ExitPlanMode": "The plan is shown to the user in foreman. Stop here: they approve it, or ask for changes, with their next message.",
}

// onControl handles a control_request (or a cancel) from the running turn.
func (m *model) onControl(a *Agent, ev rawEvent) {
	if ev.Request == nil {
		return
	}
	if ev.Type == "control_cancel_request" {
		a.dropAsk(orDefault(ev.Request.RequestID, ev.RequestID))
		return
	}
	r := ev.Request
	if r.Subtype == "elicitation" {
		s := parseElicitation(r)
		if s == nil {
			a.respond(ev.RequestID, map[string]any{"action": "decline"})
			a.add(Line{Kind: "err", Text: "declined an input request from " + orDefault(r.MCPServer, "an MCP server") + " that foreman can't show"})
			return
		}
		a.Asks = append(a.Asks, &permAsk{ReqID: ev.RequestID, Tool: "MCP " + s.Elicit.Server, Q: s})
		a.Activity = "waiting for your input: " + s.Elicit.Server
		a.dirty = true
		if m.cur() == a {
			m.showQuestion(a)
		}
		if !m.visible(a) || m.cur() != a {
			a.Unread = true
			m.note(fmt.Sprintf("%s %s: %s needs your input · alt+%d", gAsk, a.Name, s.Elicit.Server, m.tabIndex(a)+1))
		}
		return
	}
	if r.Subtype != "can_use_tool" {
		// Nothing else is expected from the CLI; an error keeps it from waiting.
		a.writeJSON(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "error", "request_id": ev.RequestID, "error": "foreman doesn't handle " + r.Subtype}})
		return
	}
	if msg, ok := autoAnswers[r.ToolName]; ok {
		a.respond(ev.RequestID, map[string]any{"behavior": "deny", "message": msg})
		return
	}
	ask := &permAsk{ReqID: ev.RequestID, Tool: orDefault(r.DisplayName, r.ToolName), Desc: r.Description,
		Input: r.Input, Suggestions: r.Suggestions, BlockedPath: r.BlockedPath}
	what := "needs permission for " + r.ToolName
	a.Activity = "waiting for permission: " + r.ToolName
	if r.ToolName == "AskUserQuestion" {
		if ask.Q = parseQuestions(r.Input); ask.Q == nil {
			a.respond(ev.RequestID, map[string]any{"behavior": "deny", "message": "The question had no questions in it. Ask in plain text instead."})
			return
		}
		what, a.Activity = "has a question", "waiting for your answer"
	}
	a.Asks = append(a.Asks, ask)
	a.dirty = true
	if !m.visible(a) || m.cur() != a {
		a.Unread = true
		m.note(fmt.Sprintf("%s %s %s · alt+%d", gAsk, a.Name, what, m.tabIndex(a)+1))
	}
}

// answer replies to the oldest waiting request: "once", "always" or "deny".
func (m *model) answer(a *Agent, how string) {
	if len(a.Asks) == 0 {
		return
	}
	if s := a.question(); s != nil {
		if how == "deny" {
			m.skipQuestions(a)
			return
		}
		for a.question() == s {
			q := s.q()
			if q.typed() || q.Options[0].open != "" {
				m.skipQuestions(a)
				break
			}
			m.chooseOption(a, 0) // the first option is the agent's recommendation
			if q.MultiSelect {
				m.confirmMulti(a)
			}
		}
		return
	}
	q := a.Asks[0]
	a.Asks = a.Asks[1:]
	sum := q.Tool
	if s := toolSummary(q.Tool, q.Input); s != "" {
		sum += " " + s
	}
	switch how {
	case "deny":
		a.denied = append(a.denied, q.Tool)
		a.respond(q.ReqID, map[string]any{"behavior": "deny", "message": "The user denied this. Carry on without it, or explain what you need it for."})
		a.add(Line{Kind: "info", Text: "denied " + ansi.Truncate(sum, 120, "…")})
	default:
		resp := map[string]any{"behavior": "allow", "updatedInput": q.Input}
		note := "allowed once: "
		if how == "always" && len(q.Suggestions) > 0 {
			resp["updatedPermissions"] = q.Suggestions
			note = "always allowed (" + suggestionLabel(q.Suggestions) + "): "
			// A suggested mode change also becomes the tab's mode, since the
			// next turn is a new process that wouldn't remember it.
			if mode := suggestedMode(q.Suggestions); mode != "" && a.Phase == phaseBuild {
				a.Mode = mode
			}
		}
		a.respond(q.ReqID, resp)
		a.add(Line{Kind: "info", Text: note + ansi.Truncate(sum, 120, "…")})
	}
	if len(a.Asks) == 0 {
		a.Activity = "thinking"
	}
}

func (a *Agent) respond(reqID string, resp map[string]any) {
	a.writeJSON(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": reqID, "response": resp}})
}

func (a *Agent) dropAsk(reqID string) {
	for i, q := range a.Asks {
		if q.ReqID == reqID {
			a.Asks = append(a.Asks[:i], a.Asks[i+1:]...)
			a.dirty = true
			return
		}
	}
}

type suggestion struct {
	Type  string `json:"type"`
	Rules []struct {
		ToolName    string `json:"toolName"`
		RuleContent string `json:"ruleContent"`
	} `json:"rules"`
	Behavior    string   `json:"behavior"`
	Mode        string   `json:"mode"`
	Directories []string `json:"directories"`
	Destination string   `json:"destination"`
}

func parseSuggestions(raw []json.RawMessage) []suggestion {
	var out []suggestion
	for _, r := range raw {
		var s suggestion
		if json.Unmarshal(r, &s) == nil {
			out = append(out, s)
		}
	}
	return out
}

// suggestionLabel says what "always" would allow, e.g. Bash(go test *).
func suggestionLabel(raw []json.RawMessage) string {
	var parts []string
	for _, s := range parseSuggestions(raw) {
		switch s.Type {
		case "addRules", "replaceRules":
			for _, r := range s.Rules {
				if r.RuleContent != "" {
					parts = append(parts, r.ToolName+"("+r.RuleContent+")")
				} else {
					parts = append(parts, r.ToolName)
				}
			}
		case "setMode":
			parts = append(parts, s.Mode+" mode")
		case "addDirectories":
			for _, d := range s.Directories {
				parts = append(parts, "access to "+shortPath(d, 40))
			}
		}
	}
	return strings.Join(parts, ", ")
}

func suggestedMode(raw []json.RawMessage) string {
	for _, s := range parseSuggestions(raw) {
		if s.Type == "setMode" && contains(permModes, s.Mode) {
			return s.Mode
		}
	}
	return ""
}

// askDetail is the full text of what the tool would do, for the card.
func askDetail(q *permAsk) []string {
	var in map[string]any
	_ = json.Unmarshal(q.Input, &in)
	str := func(k string) string { s, _ := in[k].(string); return s }
	var out []string
	switch {
	case str("command") != "":
		out = strings.Split(str("command"), "\n")
	case str("file_path") != "" && str("old_string") != "":
		out = append(out, str("file_path"))
		for _, l := range strings.Split(str("old_string"), "\n") {
			out = append(out, "- "+l)
		}
		for _, l := range strings.Split(str("new_string"), "\n") {
			out = append(out, "+ "+l)
		}
	case str("file_path") != "" && str("content") != "":
		out = append(out, str("file_path"), fmt.Sprintf("(%d lines)", strings.Count(str("content"), "\n")+1))
	default:
		if s := toolSummary(q.Tool, q.Input); s != "" {
			out = append(out, s)
		} else if len(q.Input) > 2 {
			out = append(out, string(q.Input))
		}
	}
	return out
}

// maxAskDetail is how many lines of the command or edit the card shows.
const maxAskDetail = 8

// permCard replaces the message box while the tab has a request waiting.
func (m *model) permCard(a *Agent) string {
	rows := m.permRows(a)
	title := sWarn.Bold(true).Render(fmt.Sprintf("Permission · %d %s", m.active+1, a.Name))
	foot := ""
	if n := len(a.Asks); n > 1 {
		foot = sWarn.Render(fmt.Sprintf("%d more waiting", n-1))
	}
	return card(title, foot, strings.Join(rows, "\n"), m.w, len(rows)+2, cOffset)
}

func (m *model) permRows(a *Agent) []string {
	q := a.Asks[0]
	inner := m.w - 4
	var rows []string
	head := sWarn.Bold(true).Render(gAsk+" "+q.Tool) + sText.Render(" wants to run")
	if q.Desc != "" {
		head += sDim.Render(" · " + q.Desc)
	}
	rows = append(rows, head)
	detail := askDetail(q)
	room := maxAskDetail
	for i, l := range detail {
		if i == room-1 && len(detail) > room {
			rows = append(rows, sDim.Render(fmt.Sprintf("  … %d more lines", len(detail)-i)))
			break
		}
		st := sStrong
		switch {
		case strings.HasPrefix(l, "- "):
			st = sErr
		case strings.HasPrefix(l, "+ "):
			st = sGood
		}
		rows = append(rows, "  "+st.Render(ansi.Truncate(l, inner-2, "…")))
	}
	if q.BlockedPath != "" {
		rows = append(rows, sDim.Render("  outside the allowed folders: "+shortPath(q.BlockedPath, inner-34)))
	}
	rows = append(rows, "")
	keys := []string{keyHint("y", "allow once")}
	if lab := suggestionLabel(q.Suggestions); lab != "" {
		keys = append(keys, keyHint("a", "always allow "+ansi.Truncate(lab, 50, "…")))
	}
	keys = append(keys, keyHint("n", "deny"), keyHint("esc", "deny and stop"))
	return append(rows, strings.Join(keys, "  "))
}

// bottomH is the height of what sits under the panes: the message box, or a
// permission card while the focused tab is waiting on one.
func (m *model) bottomH() int {
	if len(m.tabs) > 0 && m.cur().question() != nil {
		return m.questionH(m.cur())
	}
	if len(m.tabs) > 0 && len(m.cur().Asks) > 0 {
		return len(m.permRows(m.cur())) + 2
	}
	if len(m.tabs) > 0 && len(m.cur().offer) > 0 && len(m.cur().Asks) == 0 {
		return len(m.offerRows(m.cur())) + 2
	}
	if len(m.tabs) > 0 && !m.cur().isFile() && m.cur().pick() != nil {
		return len(m.pickRows(m.cur())) + 2
	}
	return m.input.Height() + 2
}

// onAskKey handles a key while a permission card is showing. It reports
// whether the key was used.
func (m *model) onAskKey(a *Agent, s string) bool {
	if a.question() != nil {
		return m.onQuestionKey(a, s)
	}
	switch s {
	case "y", "Y", "enter":
		m.answer(a, "once")
	case "a", "A":
		m.answer(a, "always")
	case "n", "N":
		m.answer(a, "deny")
	case "esc":
		for len(a.Asks) > 0 {
			m.answer(a, "deny")
		}
		a.StopNote = "interrupted"
		a.Queue = nil
		a.kill()
		m.note("denied, stopping " + a.Name)
	default:
		return false
	}
	return true
}
