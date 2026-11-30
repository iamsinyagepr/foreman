package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Everything lives under one folder: state.json (tabs, transcripts, last
// rate-limit reading) and usage.jsonl (one line per finished turn, append-only).
// It is ~/.foreman, or FOREMAN_HOME. Before the app was called foreman it was
// ~/.upskale-agents (or UPSKALE_AGENTS_HOME): that setting is still honoured,
// and the old folder is used until migrateDataDir has moved it.
func dataDir() string {
	for _, v := range []string{"FOREMAN_HOME", "UPSKALE_AGENTS_HOME"} {
		if d := os.Getenv(v); d != "" {
			return d
		}
	}
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".foreman")
	if _, err := os.Stat(dir); err != nil {
		if old := legacyDataDir(); old != "" {
			if _, err := os.Stat(old); err == nil {
				return old
			}
		}
	}
	return dir
}

// legacyDataDir is where the data lived before the rename.
func legacyDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".upskale-agents")
}

// migrateDataDir moves ~/.upskale-agents to ~/.foreman, once. While a window
// of the old app still has it open the move fails, and the old folder keeps
// being used until a later launch manages it.
func migrateDataDir() {
	if os.Getenv("FOREMAN_HOME") != "" || os.Getenv("UPSKALE_AGENTS_HOME") != "" {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	dir, old := filepath.Join(home, ".foreman"), legacyDataDir()
	if _, err := os.Stat(dir); err == nil {
		return
	}
	if _, err := os.Stat(old); err != nil {
		return
	}
	_ = os.Rename(old, dir)
}

type Usage struct {
	Turns         int   `json:"turns"`
	CostMicros    int64 `json:"cost_micros"`
	InputTokens   int64 `json:"in"`
	OutputTokens  int64 `json:"out"`
	CacheRead     int64 `json:"cache_read"`
	CacheCreation int64 `json:"cache_write"`
	DurationMs    int64 `json:"duration_ms"`
	// Share of the plan's 5-hour and weekly limits this usage consumed (0..1),
	// measured as the rise in utilization the CLI reports across the turn.
	Pct5h float64 `json:"pct_5h,omitempty"`
	Pct7d float64 `json:"pct_7d,omitempty"`
}

func (u *Usage) add(o Usage) {
	u.Pct5h += o.Pct5h
	u.Pct7d += o.Pct7d
	u.Turns += o.Turns
	u.CostMicros += o.CostMicros
	u.InputTokens += o.InputTokens
	u.OutputTokens += o.OutputTokens
	u.CacheRead += o.CacheRead
	u.CacheCreation += o.CacheCreation
	u.DurationMs += o.DurationMs
}

type RateWindow struct {
	Utilization float64 `json:"utilization"` // 0..1
	ResetsAt    int64   `json:"resets_at"`   // unix seconds
	Status      string  `json:"status"`
}

type savedTab struct {
	ID        string     `json:"id,omitempty"`
	Color     int        `json:"color"`
	Name      string     `json:"name"`
	Kind      string     `json:"kind,omitempty"` // "file" for an open file
	Path      string     `json:"path,omitempty"`
	Cwd       string     `json:"cwd"`
	Model     string     `json:"model,omitempty"`
	Mode      string     `json:"mode,omitempty"`
	Effort    string     `json:"effort,omitempty"`
	Phase     string     `json:"phase,omitempty"` // "plan" or "build"
	SessionID string     `json:"session_id,omitempty"`
	Stage     int        `json:"stage"`

	// A tab made by a prompt from another program (inbox.go).
	MCPConfig        string `json:"mcp_config,omitempty"`
	Settings         string `json:"settings,omitempty"`
	SystemPromptFile string `json:"system_prompt_file,omitempty"`
	Plan      []PlanItem `json:"plan,omitempty"`
	Usage     Usage      `json:"usage"`
	Context   int64      `json:"context,omitempty"`
	Lines     []Line     `json:"lines,omitempty"`

	// Asleep on the plan's limits until this time, then sends SleepPrompt.
	SleepUntil  time.Time `json:"sleep_until,omitzero"`
	SleepWhy    string    `json:"sleep_why,omitempty"`
	SleepPrompt string    `json:"sleep_prompt,omitempty"`

	// Parallel workers (split.go).
	Parent string    `json:"parent,omitempty"`
	Worker int       `json:"worker,omitempty"`
	Split  *splitRun `json:"split,omitempty"`
}

type savedState struct {
	Tabs   []savedTab            `json:"tabs"`
	Active int                   `json:"active"`
	Limits map[string]RateWindow `json:"limits,omitempty"`
	Layout int                   `json:"layout,omitempty"` // number of panes
	Theme  string                `json:"theme,omitempty"`  // the code editor's syntax theme
	Panes  []string              `json:"panes,omitempty"`  // tab id per pane, "" = empty

	NoAutoSplit bool `json:"no_auto_split,omitempty"` // /parallel off: don't offer splits
}

const maxSavedLines = 600

func loadState() (savedState, error) {
	var s savedState
	b, err := os.ReadFile(statePath())
	if err != nil {
		return s, err
	}
	err = json.Unmarshal(b, &s)
	return s, err
}

func saveState(s savedState) error {
	if err := os.MkdirAll(dataDir(), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return err
	}
	p := statePath()
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// ---- usage ledger --------------------------------------------------------

type LedgerEntry struct {
	At        time.Time        `json:"at"`
	TabID     string           `json:"tab_id,omitempty"`
	Tab       string           `json:"tab"`
	Cwd       string           `json:"cwd"`
	SessionID string           `json:"session_id"`
	Models    map[string]int64 `json:"models"` // model -> cost micros
	Usage     Usage            `json:"usage"`
	IsError   bool             `json:"is_error,omitempty"`
}

func appendLedger(e LedgerEntry) error {
	if err := os.MkdirAll(dataDir(), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dataDir(), "usage.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	b, _ := json.Marshal(e)
	_, err = f.Write(append(b, '\n'))
	return err
}

func loadLedger() []LedgerEntry {
	f, err := os.Open(filepath.Join(dataDir(), "usage.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []LedgerEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var e LedgerEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}

// usageReport is everything the usage view shows, in shares of the plan
// limits (0..1). It only counts turns run from this tool.
type usageReport struct {
	Window5h, Week, Today Usage
	ByAgent, ByDir, Days  []pctRow
}

type pctRow struct {
	Key   string
	Pct   float64 // share of the weekly limit
	Turns int
}

func windowStart(limits map[string]RateWindow, key string, span time.Duration, now time.Time) time.Time {
	if w, ok := limits[key]; ok && w.ResetsAt > 0 {
		return time.Unix(w.ResetsAt, 0).Add(-span)
	}
	return now.Add(-span)
}

func buildReport(entries []LedgerEntry, limits map[string]RateWindow, now time.Time) usageReport {
	var r usageReport
	start5 := windowStart(limits, "five_hour", 5*time.Hour, now)
	startW := windowStart(limits, "seven_day", 7*24*time.Hour, now)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	agents, dirs, days := map[string]*pctRow{}, map[string]*pctRow{}, map[string]*pctRow{}
	for i := 13; i >= 0; i-- {
		k := day.AddDate(0, 0, -i).Format("01-02")
		days[k] = &pctRow{Key: k}
	}
	bump := func(m map[string]*pctRow, key string, u Usage) {
		x := m[key]
		if x == nil {
			x = &pctRow{Key: key}
			m[key] = x
		}
		x.Pct += u.Pct7d
		x.Turns += u.Turns
	}
	names := map[string]string{} // tab id -> latest name
	for _, e := range entries {
		at := e.At.In(now.Location())
		if !at.Before(start5) {
			r.Window5h.add(e.Usage)
		}
		if !at.Before(day) {
			r.Today.add(e.Usage)
		}
		if !at.Before(startW) {
			r.Week.add(e.Usage)
			id := orDefault(e.TabID, e.Tab)
			names[id] = e.Tab
			bump(agents, id, e.Usage)
		}
		if !at.Before(day.AddDate(0, 0, -29)) {
			bump(dirs, e.Cwd, e.Usage)
		}
		if d := days[at.Format("01-02")]; d != nil && !at.Before(day.AddDate(0, 0, -13)) {
			d.Pct += e.Usage.Pct7d
			d.Turns += e.Usage.Turns
		}
	}
	flatten := func(m map[string]*pctRow) []pctRow {
		out := make([]pctRow, 0, len(m))
		for _, v := range m {
			out = append(out, *v)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Pct != out[j].Pct {
				return out[i].Pct > out[j].Pct
			}
			return out[i].Turns > out[j].Turns
		})
		return out
	}
	r.ByAgent, r.ByDir = flatten(agents), flatten(dirs)
	for i := range r.ByAgent {
		r.ByAgent[i].Key = names[r.ByAgent[i].Key]
	}
	for i := 13; i >= 0; i-- {
		r.Days = append(r.Days, *days[day.AddDate(0, 0, -i).Format("01-02")])
	}
	return r
}
