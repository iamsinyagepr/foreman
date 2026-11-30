package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The inbox lets another program (duet code, duet dev's Code and Claude
// buttons) hand a file to the window already open for a project instead of
// opening a second one: it writes inbox-<profile>.json, which is read here
// every second, then this window comes to the front.

type inboxMsg struct{}

type inboxRequest struct {
	Open string `json:"open"`
	Line int    `json:"line"`

	// A prompt for an agent in Dir (Upskale Studio's "Prompt at…"): sent to
	// the agent tab already working there, or a new one named Name. The
	// rest configure a new tab's claude: an MCP config, a settings file
	// (passed explicitly, as a folder's own isn't read until it's trusted),
	// and a file of instructions appended to the system prompt. Build skips
	// the plan step: the request is a small edit, done straight away.
	Prompt           string `json:"prompt,omitempty"`
	Dir              string `json:"dir,omitempty"`
	Name             string `json:"name,omitempty"`
	MCPConfig        string `json:"mcpConfig,omitempty"`
	Settings         string `json:"settings,omitempty"`
	SystemPromptFile string `json:"systemPromptFile,omitempty"`
	Build            bool   `json:"build,omitempty"`
}

func inboxPath() string {
	return filepath.Join(dataDir(), "inbox-"+orDefault(profile, "default")+".json")
}

func inboxTick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return inboxMsg{} })
}

// readInbox takes the waiting request, if there is one.
// It also looks in the data folder from before the rename, where programs
// written for the old name (duet) still leave their requests.
func readInbox() (inboxRequest, bool) {
	paths := []string{inboxPath()}
	if old := legacyDataDir(); old != "" {
		if p := filepath.Join(old, filepath.Base(inboxPath())); p != paths[0] {
			paths = append(paths, p)
		}
	}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		_ = os.Remove(p)
		var r inboxRequest
		if json.Unmarshal(b, &r) != nil {
			continue
		}
		return r, true
	}
	return inboxRequest{}, false
}

// handleInbox opens the requested file at its line, sends a prompt, or
// shows an agent.
func (m *model) handleInbox(r inboxRequest) tea.Cmd {
	if r.Prompt != "" {
		cmd := m.promptFromInbox(r)
		raiseWindow()
		return cmd
	}
	if r.Open != "" {
		if err := m.openFile(r.Open, m.cfg.startDir); err != nil {
			m.note(err.Error())
		} else if r.Line > 0 {
			m.cur().Edit.Goto(r.Line-1, 0)
		}
	} else {
		for i, t := range m.tabs {
			if !t.isFile() {
				m.show(i)
				break
			}
		}
	}
	raiseWindow()
	return nil
}

// sameFolder compares folders as the file system does: case-insensitively on
// Windows, where Studio and a shell can spell one differently.
func sameFolder(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// promptFromInbox sends r's prompt to the agent tab working in r.Dir (not a
// parallel worker), or to a new one there, and shows it.
func (m *model) promptFromInbox(r inboxRequest) tea.Cmd {
	dir := orDefault(r.Dir, m.cfg.startDir)
	var a *Agent
	for _, t := range m.tabs {
		if !t.isFile() && t.Parent == "" && sameFolder(t.Cwd, dir) {
			a = t
			break
		}
	}
	if a == nil {
		a = newAgent(orDefault(r.Name, filepath.Base(dir)), dir, "", "acceptEdits")
		m.addTab(a)
	}
	// The request's claude settings, kept on the tab for its later turns.
	if r.MCPConfig != "" {
		a.MCPConfig = r.MCPConfig
	}
	if r.Settings != "" {
		a.Settings = r.Settings
	}
	if r.SystemPromptFile != "" {
		a.SystemPromptFile = r.SystemPromptFile
	}
	if r.Build && !a.running() {
		a.Phase = phaseBuild
	}
	m.show(m.tabIndex(a))
	return m.submit(a, r.Prompt)
}
