package main

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
)

// rawEvent is one line of `claude -p --output-format stream-json --verbose`.
// Only the fields this tool reads are declared; the rest is ignored.
type rawEvent struct {
	Type            string  `json:"type"`
	Subtype         string  `json:"subtype"`
	SessionID       string  `json:"session_id"`
	Model           string  `json:"model"`
	PermissionMode  string  `json:"permissionMode"`
	ParentToolUseID *string `json:"parent_tool_use_id"`
	Message         *struct {
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *apiUsage       `json:"usage"`
	} `json:"message"`

	// type == "result"
	IsError      bool      `json:"is_error"`
	Result       string    `json:"result"`
	NumTurns     int       `json:"num_turns"`
	DurationMs   int64     `json:"duration_ms"`
	TotalCostUSD float64   `json:"total_cost_usd"`
	Usage        *apiUsage `json:"usage"`
	ModelUsage   map[string]struct {
		CostUSD float64 `json:"costUSD"`
	} `json:"modelUsage"`
	PermissionDenials []struct {
		ToolName string `json:"tool_name"`
	} `json:"permission_denials"`

	// type == "control_request" / "control_cancel_request" (permission.go)
	RequestID string       `json:"request_id"`
	Request   *ctrlRequest `json:"request"`

	// type == "rate_limit_event"
	RateLimitInfo *struct {
		UnifiedWindows map[string]struct {
			Utilization float64 `json:"utilization"`
			ResetsAt    int64   `json:"resetsAt"`
			Status      string  `json:"status"`
		} `json:"unifiedWindows"`
	} `json:"rate_limit_info"`
}

type apiUsage struct {
	InputTokens   int64 `json:"input_tokens"`
	OutputTokens  int64 `json:"output_tokens"`
	CacheRead     int64 `json:"cache_read_input_tokens"`
	CacheCreation int64 `json:"cache_creation_input_tokens"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Name      string          `json:"name"`
	ID        string          `json:"id"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// micros converts a dollar amount reported by the CLI into integer
// micro-dollars, so sums never accumulate float error.
func micros(usd float64) int64 { return int64(math.Round(usd * 1e6)) }

func fmtUSD(m int64) string {
	if m > 0 && m < 5000 {
		return "<$0.01"
	}
	cents := (m + 5000) / 10000
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
}

func fmtTok(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

func (e *rawEvent) blocks() []block {
	if e.Message == nil || len(e.Message.Content) == 0 {
		return nil
	}
	var bs []block
	if json.Unmarshal(e.Message.Content, &bs) == nil {
		return bs
	}
	var s string
	if json.Unmarshal(e.Message.Content, &s) == nil {
		return []block{{Type: "text", Text: s}}
	}
	return nil
}

// toolSummary picks the one input field that says what a tool call is doing.
func toolSummary(name string, input json.RawMessage) string {
	var m map[string]any
	_ = json.Unmarshal(input, &m)
	str := func(k string) string { s, _ := m[k].(string); return s }
	for _, k := range []string{"command", "file_path", "notebook_path", "pattern", "description", "query", "url", "prompt", "skill", "subject"} {
		if s := str(k); s != "" {
			s = strings.ReplaceAll(s, "\n", " / ")
			if name == "Grep" && str("path") != "" {
				s += "  in " + str("path")
			}
			return s
		}
	}
	for _, v := range m {
		if s, ok := v.(string); ok && s != "" {
			return strings.ReplaceAll(s, "\n", " ")
		}
	}
	return ""
}

// resultText flattens a tool_result content (string or array of text blocks).
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var bs []block
	if json.Unmarshal(raw, &bs) == nil {
		var parts []string
		for _, b := range bs {
			if b.Type == "text" {
				parts = append(parts, b.Text)
			} else if b.Type != "" {
				parts = append(parts, "["+b.Type+"]")
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// ---- plan tracking -------------------------------------------------------

const (
	planPending = iota
	planActive
	planDone
)

type PlanItem struct {
	Text  string `json:"t"`
	State int    `json:"s"`
}

var checklistRe = regexp.MustCompile(`^\s*(?:[-*]|\d+\.)\s+\[([ xX~>\-])\]\s+(.+?)\s*$`)

// parseChecklist returns the markdown checklist in text, if it has 2+ items.
func parseChecklist(text string) []PlanItem {
	var items []PlanItem
	for _, ln := range strings.Split(text, "\n") {
		mm := checklistRe.FindStringSubmatch(ln)
		if mm == nil {
			continue
		}
		st := planPending
		switch mm[1] {
		case "x", "X":
			st = planDone
		case "~", ">", "-":
			st = planActive
		}
		items = append(items, PlanItem{Text: strings.Trim(mm[2], "*_` "), State: st})
	}
	if len(items) < 2 {
		return nil
	}
	return items
}

// parseTodoWrite reads the TodoWrite tool's input, when the CLI offers it.
func parseTodoWrite(input json.RawMessage) []PlanItem {
	var in struct {
		Todos []struct {
			Content    string `json:"content"`
			ActiveForm string `json:"activeForm"`
			Status     string `json:"status"`
		} `json:"todos"`
	}
	if json.Unmarshal(input, &in) != nil || len(in.Todos) == 0 {
		return nil
	}
	items := make([]PlanItem, 0, len(in.Todos))
	for _, t := range in.Todos {
		st := planPending
		switch t.Status {
		case "in_progress":
			st = planActive
		case "completed":
			st = planDone
		}
		items = append(items, PlanItem{Text: t.Content, State: st})
	}
	return items
}

func planProgress(p []PlanItem) (done, total int) {
	for _, it := range p {
		if it.State == planDone {
			done++
		}
	}
	return done, len(p)
}

const planInstruction = "You are running inside foreman, a terminal that runs several agents side by side and shows each one's progress. " +
	"For any task with more than one step, first write your plan as a markdown checklist, one step per line, like: - [ ] step. " +
	"Each time you start or finish a step, print the full checklist again with finished steps as - [x] and the current step as - [~]. " +
	"Keep steps short (under 60 characters)."
