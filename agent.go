package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var stages = []string{"Backlog", "Planning", "Building", "Review", "Done"}

const (
	stIdle = iota
	stRunning
	stError
)

// Line is one entry of a tab's transcript.
type Line struct {
	Kind string `json:"k"` // you, ai, tool, res, info, err, done
	Text string `json:"t"`
	Sub  bool   `json:"s,omitempty"` // emitted inside a subagent
	Err  bool   `json:"e,omitempty"`
}

// Agent is one tab: a Claude Code session plus what we track about it.
// Each turn is its own `claude -p --resume <session>` process, so an
// interrupt is just killing that process and nothing outlives the turn.
type Agent struct {
	ID                     string
	Color                  int    // index into agentPalette
	Name, Cwd, Model, Mode string // Mode: the permission mode for implementing
	Effort                 string // --effort for every turn; "" is defaultEffort
	Phase                  string // phasePlan until the plan is written, then phaseBuild
	turnPhase              string // the phase the running turn started in
	planReady              bool   // a plan just finished: enter on its own implements it
	SessionID              string
	Edit                   *Editor // set when the tab is an open file, not an agent
	Stage                  int
	Plan                   []PlanItem
	Usage                  Usage
	Context                int64 // tokens in the context window after the last call
	Lines                  []Line

	Status    int
	Activity  string // what it is doing right now
	TurnStart time.Time
	Queue     []string
	Unread    bool
	StopNote  string

	pend5h float64 // limit rise seen during the running turn
	pend7d float64

	// Sleeping on the plan's limits (see sleep.go): until when, why, and
	// what to send on waking. sleepUntil/sleepWhy hold them while the turn
	// that hit the limit is being stopped.
	SleepUntil            time.Time
	SleepWhy, SleepPrompt string
	sleepUntil            time.Time
	sleepWhy              string

	// Permission requests waiting for an answer (permission.go), and the
	// tools the user denied this turn. Neither is saved: they end with the turn.
	Asks   []*permAsk
	denied []string

	// Parallel workers (split.go): a worker's main tab and its number there,
	// and on a main tab the split in progress. splitting marks the turn
	// that divides the plan; reviewReady the merge that just finished.
	Parent      string
	Worker      int
	Split       *splitRun
	splitting   bool
	splitWas    bool // planReady before the split turn, restored if nothing splits
	reviewReady bool
	reviewNote  string
	busy        string      // git work for the split, running in the background
	offerSplits bool        // this turn is asked to mark parts that could run in parallel (offer.go)
	splitCheck  string      // the message a split check is deciding about
	offer       []splitTask // the parallel split waiting on the card
	offerText   string      // what enter runs instead ("" after a plan: implement it)

	// Set by a prompt from another program (inbox.go: Upskale Studio): the
	// MCP config, settings file and appended instructions each turn passes.
	MCPConfig        string
	Settings         string
	SystemPromptFile string

	gen        int // bumps every turn so events from a killed process are ignored
	cmd        *exec.Cmd
	stdin      io.WriteCloser // the turn's stream-json input; closed once it ends
	stdinMu    sync.Mutex
	follow     bool // viewport sticks to the bottom
	yoff       int
	cacheLines []string
	cacheW     int
	dirty      bool
}

func newAgent(name, cwd, model, mode string) *Agent {
	return &Agent{ID: newID(), Name: name, Cwd: cwd, Model: model, Mode: mode, Phase: phasePlan, follow: true, dirty: true}
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (a *Agent) color() lipgloss.Color { return agentPalette[a.Color%len(agentPalette)] }

// fmtPct renders a share (0..1) of a plan limit.
func fmtPct(f float64) string {
	switch {
	case f <= 0:
		return "0%"
	case f < 0.005:
		return "<1%"
	}
	return fmt.Sprintf("%d%%", int(f*100+0.5))
}

func (a *Agent) add(l Line) {
	a.Lines = append(a.Lines, l)
	a.dirty = true
}

func (a *Agent) running() bool { return a.Status == stRunning }

// ---- messages from process goroutines ----------------------------------

type agentEventMsg struct {
	agent *Agent
	gen   int
	ev    rawEvent
}

type agentDoneMsg struct {
	agent  *Agent
	gen    int
	err    error
	stderr string
}

var claudePath = "claude"

func childEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		// Don't let the child think it is nested inside another Claude Code session.
		if strings.HasPrefix(kv, "CLAUDECODE=") || strings.HasPrefix(kv, "CLAUDE_CODE_ENTRYPOINT=") {
			continue
		}
		env = append(env, kv)
	}
	return env
}

// start launches one turn. send delivers messages back to the UI loop.
// The rule every task follows: it starts in plan mode, and once the plan is
// written the tab switches to implementing it in the tab's own permission
// mode. Both run at the tab's effort (/effort), medium unless changed.
const (
	phasePlan  = "plan"
	phaseBuild = "build"

	defaultEffort = "medium"
)

// efforts are the levels /effort offers, lowest first.
var efforts = []string{"low", "medium", "high", "max"}

// turnMode and turnEffort are what the next turn runs with.
func (a *Agent) turnMode() string {
	if a.Phase != phaseBuild || a.splitting {
		return "plan"
	}
	return orDefault(a.Mode, "default")
}

func (a *Agent) turnEffort() string { return orDefault(a.Effort, defaultEffort) }

func (a *Agent) args(planPrompt bool) []string {
	// The prompt goes in as a stream-json message so the same pipe can carry
	// answers to permission requests (--permission-prompt-tool stdio).
	args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--permission-prompt-tool", "stdio"}
	if a.SessionID != "" {
		args = append(args, "--resume", a.SessionID)
	}
	if a.Model != "" {
		args = append(args, "--model", a.Model)
	}
	if m := a.turnMode(); m != "default" {
		args = append(args, "--permission-mode", m)
	}
	args = append(args, "--effort", a.turnEffort())
	if a.MCPConfig != "" {
		args = append(args, "--mcp-config", a.MCPConfig)
	}
	if a.Settings != "" {
		args = append(args, "--settings", a.Settings)
	}
	var extra []string
	// The requester's instructions first, read each turn so a rewritten file
	// (Studio rewrites its CLAUDE.md before each prompt) is the one used.
	if a.SystemPromptFile != "" {
		if b, err := os.ReadFile(a.SystemPromptFile); err == nil && len(b) > 0 {
			extra = append(extra, string(b))
		}
	}
	if planPrompt {
		extra = append(extra, planInstruction)
	}
	if a.offerSplits {
		extra = append(extra, splitPlanInstruction)
	}
	if len(extra) > 0 {
		args = append(args, "--append-system-prompt", strings.Join(extra, "\n\n"))
	}
	return args
}

// startTurn starts a turn; tests swap it to run without claude.
var startTurn = (*Agent).start

func (a *Agent) start(prompt string, planPrompt bool, send func(tea.Msg)) error {
	a.turnPhase = orDefault(a.Phase, phasePlan)
	cmd := exec.Command(claudePath, a.args(planPrompt)...)
	cmd.Dir = a.Cwd
	cmd.Env = childEnv()
	hideWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr tailBuf
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	a.gen++
	gen := a.gen
	a.cmd = cmd
	a.stdinMu.Lock()
	a.stdin = stdin
	a.stdinMu.Unlock()
	a.Asks, a.denied = nil, nil
	// Written off the UI goroutine: a long prompt can fill the pipe before
	// the CLI starts reading it.
	go a.writeJSON(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": prompt},
		"parent_tool_use_id": nil, "session_id": ""})
	a.Status = stRunning
	a.TurnStart = time.Now()
	a.Activity = "thinking"
	a.StopNote = ""

	go func() {
		r := bufio.NewReaderSize(stdout, 64*1024)
		for {
			line, err := r.ReadBytes('\n')
			if len(bytes.TrimSpace(line)) > 0 {
				var ev rawEvent
				if json.Unmarshal(line, &ev) == nil {
					send(agentEventMsg{agent: a, gen: gen, ev: ev})
				}
			}
			if err != nil {
				if err != io.EOF {
					stderr.Write([]byte(err.Error()))
				}
				break
			}
		}
		werr := cmd.Wait()
		send(agentDoneMsg{agent: a, gen: gen, err: werr, stderr: stderr.String()})
	}()
	return nil
}

// writeJSON sends one line to the running turn's input, if it's still open.
func (a *Agent) writeJSON(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	a.stdinMu.Lock()
	defer a.stdinMu.Unlock()
	if a.stdin != nil {
		_, _ = a.stdin.Write(append(b, '\n'))
	}
}

// closeInput ends the turn's input, which lets the CLI exit once it's done.
func (a *Agent) closeInput() {
	a.stdinMu.Lock()
	defer a.stdinMu.Unlock()
	if a.stdin != nil {
		_ = a.stdin.Close()
		a.stdin = nil
	}
}

// kill stops the running turn and any tools it spawned.
func (a *Agent) kill() {
	a.Asks = nil
	a.closeInput()
	if a.cmd == nil || a.cmd.Process == nil {
		return
	}
	pid := a.cmd.Process.Pid
	if runtime.GOOS == "windows" {
		k := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
		hideWindow(k)
		if k.Run() == nil {
			return
		}
	}
	_ = a.cmd.Process.Kill()
}

// tailBuf keeps the last 4KB written to it (stderr of a turn).
type tailBuf struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 4096 {
		t.buf = t.buf[len(t.buf)-4096:]
	}
	return len(p), nil
}

func (t *tailBuf) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

// ---- applying events -----------------------------------------------------

// apply folds one stream-json event into the agent. It returns a ledger
// entry when a turn finished, and rate-limit windows when reported.
func (a *Agent) apply(ev rawEvent) (*LedgerEntry, map[string]RateWindow) {
	sub := ev.ParentToolUseID != nil && *ev.ParentToolUseID != ""
	switch ev.Type {
	case "system":
		if ev.Subtype == "init" {
			if ev.SessionID != "" {
				a.SessionID = ev.SessionID
			}
			if a.Model == "" && ev.Model != "" {
				a.Activity = "thinking · " + ev.Model
			}
		}
	case "assistant":
		if ev.Message != nil && ev.Message.Usage != nil && !sub {
			u := ev.Message.Usage
			a.Context = u.InputTokens + u.CacheRead + u.CacheCreation + u.OutputTokens
		}
		for _, b := range ev.blocks() {
			switch b.Type {
			case "text":
				t := strings.TrimSpace(b.Text)
				if t == "" {
					continue
				}
				if p := parseChecklist(t); p != nil && !sub {
					a.Plan = p
				}
				a.add(Line{Kind: "ai", Text: t, Sub: sub})
				a.Activity = "writing"
			case "tool_use":
				sum := toolSummary(b.Name, b.Input)
				if b.Name == "ExitPlanMode" {
					var in struct {
						Plan string `json:"plan"`
					}
					if json.Unmarshal(b.Input, &in) == nil && strings.TrimSpace(in.Plan) != "" {
						if p := parseChecklist(in.Plan); p != nil && !sub {
							a.Plan = p
						}
						a.add(Line{Kind: "ai", Text: strings.TrimSpace(in.Plan), Sub: sub})
					}
					a.Activity = "plan ready"
					continue
				}
				if b.Name == "TodoWrite" {
					if p := parseTodoWrite(b.Input); p != nil {
						a.Plan = p
					}
					sum = "updated plan"
				}
				a.add(Line{Kind: "tool", Text: b.Name + "\x00" + sum, Sub: sub})
				a.Activity = strings.TrimSpace(b.Name + " " + sum)
			case "thinking":
				a.Activity = "thinking"
			}
		}
	case "user":
		for _, b := range ev.blocks() {
			if b.Type != "tool_result" {
				continue
			}
			a.add(Line{Kind: "res", Text: resultText(b.Content), Sub: sub, Err: b.IsError})
		}
		a.Activity = "thinking"
	case "rate_limit_event":
		if ev.RateLimitInfo == nil {
			return nil, nil
		}
		w := map[string]RateWindow{}
		for k, v := range ev.RateLimitInfo.UnifiedWindows {
			w[k] = RateWindow{Utilization: v.Utilization, ResetsAt: v.ResetsAt, Status: v.Status}
		}
		return nil, w
	case "result":
		a.closeInput() // the turn is over: with its input closed the CLI exits
		u := Usage{Turns: 1, CostMicros: micros(ev.TotalCostUSD), DurationMs: ev.DurationMs, Pct5h: a.pend5h, Pct7d: a.pend7d}
		a.pend5h, a.pend7d = 0, 0
		if ev.Usage != nil {
			u.InputTokens, u.OutputTokens = ev.Usage.InputTokens, ev.Usage.OutputTokens
			u.CacheRead, u.CacheCreation = ev.Usage.CacheRead, ev.Usage.CacheCreation
		}
		a.Usage.add(u)
		if ev.SessionID != "" {
			a.SessionID = ev.SessionID
		}
		if ev.IsError || (ev.Subtype != "" && ev.Subtype != "success") {
			msg := ev.Result
			if msg == "" {
				msg = ev.Subtype
			}
			a.add(Line{Kind: "err", Text: msg})
			a.StopNote = "error"
		}
		a.Asks = nil
		seen := map[string]bool{}
		for _, t := range a.denied {
			seen[t] = true // the user said no: that needs no hint
		}
		var names []string
		for _, d := range ev.PermissionDenials {
			// Asking to leave plan mode just means the plan is done: the app
			// switches to implementing itself.
			if d.ToolName == "ExitPlanMode" || seen[d.ToolName] {
				continue
			}
			seen[d.ToolName] = true
			names = append(names, d.ToolName)
		}
		if len(names) > 0 && a.turnPhase == phasePlan {
			a.add(Line{Kind: "info", Text: "planning is read-only: " + strings.Join(names, ", ") + " will run once the plan is implemented"})
		} else if len(names) > 0 {
			hint := "/mode acceptEdits (edits) or /mode bypassPermissions (everything), or allow it on the card"
			if a.Mode == "acceptEdits" {
				hint = "/mode bypassPermissions to allow every tool"
			}
			a.add(Line{Kind: "err", Text: fmt.Sprintf("permission denied for %s in %s mode — %s, then ask again",
				strings.Join(names, ", "), orDefault(a.Mode, "default"), hint)})
		}
		a.add(Line{Kind: "done", Text: fmt.Sprintf("%s · 5h +%s · week +%s · %s out", fmtDur(time.Duration(ev.DurationMs)*time.Millisecond), fmtPct(u.Pct5h), fmtPct(u.Pct7d), fmtTok(u.OutputTokens))})
		models := map[string]int64{}
		for m, mu := range ev.ModelUsage {
			models[m] = micros(mu.CostUSD)
		}
		return &LedgerEntry{At: time.Now(), TabID: a.ID, Tab: a.Name, Cwd: a.Cwd, SessionID: a.SessionID, Models: models, Usage: u, IsError: ev.IsError}, nil
	}
	return nil, nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func fmtDur(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

func (a *Agent) toSaved() savedTab {
	lines := a.Lines
	if len(lines) > maxSavedLines {
		lines = lines[len(lines)-maxSavedLines:]
	}
	if a.Edit != nil {
		return savedTab{ID: a.ID, Color: a.Color, Name: a.Name, Cwd: a.Cwd, Kind: "file", Path: a.Edit.Path}
	}
	return savedTab{ID: a.ID, Color: a.Color, Name: a.Name, Cwd: a.Cwd, Model: a.Model, Mode: a.Mode, Effort: a.Effort, Phase: a.Phase, SessionID: a.SessionID,
		MCPConfig: a.MCPConfig, Settings: a.Settings, SystemPromptFile: a.SystemPromptFile,
		Stage: a.Stage, Plan: a.Plan, Usage: a.Usage, Context: a.Context, Lines: lines,
		SleepUntil: a.SleepUntil, SleepWhy: a.SleepWhy, SleepPrompt: a.SleepPrompt,
		Parent: a.Parent, Worker: a.Worker, Split: a.Split}
}

func agentFromSaved(s savedTab) *Agent {
	a := newAgent(s.Name, s.Cwd, s.Model, s.Mode)
	if s.ID != "" {
		a.ID = s.ID
	}
	a.Color = s.Color
	if s.Kind == "file" {
		e, err := openEditor(s.Path)
		if err != nil {
			e = &Editor{Path: s.Path, lines: [][]rune{{}}, hlVer: -1, indent: "  ", message: err.Error()}
		}
		a.Edit = e
	}
	a.SessionID, a.Stage, a.Plan, a.Usage, a.Context, a.Lines = s.SessionID, s.Stage, s.Plan, s.Usage, s.Context, s.Lines
	a.Phase = orDefault(s.Phase, phasePlan)
	a.Effort = s.Effort
	a.MCPConfig, a.Settings, a.SystemPromptFile = s.MCPConfig, s.Settings, s.SystemPromptFile
	a.SleepUntil, a.SleepWhy, a.SleepPrompt = s.SleepUntil, s.SleepWhy, s.SleepPrompt
	a.Parent, a.Worker, a.Split = s.Parent, s.Worker, s.Split
	if a.Split != nil && a.Split.Locks == nil {
		a.Split.Locks = map[string]string{}
	}
	return a
}
