package main

import (
	"encoding/json"
	"os"
	"path/filepath"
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

// handleInbox opens the requested file at its line, or shows an agent.
func (m *model) handleInbox(r inboxRequest) {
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
}
