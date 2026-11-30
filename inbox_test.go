package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// A prompt in the inbox (Upskale Studio's "Prompt at…") goes to the tab
// already working in its folder, or a new one there with the request's
// claude settings, which every later turn passes too.
func TestInboxPromptFindsOrMakesTheTab(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	var sent []string
	was := startTurn
	startTurn = func(a *Agent, prompt string, _ bool, _ func(tea.Msg)) error {
		sent = append(sent, a.Name+": "+prompt)
		a.Status = stRunning
		return nil
	}
	t.Cleanup(func() { startTurn = was })

	home := t.TempDir()
	studio := t.TempDir()
	prompt := filepath.Join(studio, "CLAUDE.md")
	if err := os.WriteFile(prompt, []byte("Studio's rules."), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newModel(config{startDir: home, fresh: true})
	m.send = func(tea.Msg) {}
	tabs := len(m.tabs)

	req := inboxRequest{Prompt: "make it bold", Dir: studio, Name: "Storefront", MCPConfig: filepath.Join(studio, ".claude", "studio-mcp.json"),
		Settings: filepath.Join(studio, ".claude", "settings.json"), SystemPromptFile: prompt, Build: true}
	m.handleInbox(req)
	if len(m.tabs) != tabs+1 {
		t.Fatalf("want a new tab, have %d", len(m.tabs))
	}
	a := m.cur()
	if a.Name != "Storefront" || a.Cwd != studio || a.Phase != phaseBuild || a.Mode != "acceptEdits" {
		t.Fatalf("tab %+v", a)
	}
	if !slices.Equal(sent, []string{"Storefront: make it bold"}) {
		t.Fatalf("sent %v", sent)
	}
	args := strings.Join(a.args(true), "\x00")
	for _, want := range []string{"--mcp-config\x00" + req.MCPConfig, "--settings\x00" + req.Settings, "Studio's rules."} {
		if !strings.Contains(args, want) {
			t.Fatalf("%q missing from %q", want, args)
		}
	}

	// The same folder again (spelt differently on Windows): the same tab,
	// queued behind its running turn.
	again := req
	again.Prompt = "and blue"
	if filepath.Separator == '\\' {
		again.Dir = strings.ToUpper(studio)
	}
	m.handleInbox(again)
	if len(m.tabs) != tabs+1 || len(a.Queue) != 1 || a.Queue[0] != "and blue" {
		t.Fatalf("tabs %d queue %v", len(m.tabs), a.Queue)
	}

	// Saved and restored with its settings.
	b := agentFromSaved(a.toSaved())
	if b.MCPConfig != a.MCPConfig || b.Settings != a.Settings || b.SystemPromptFile != a.SystemPromptFile {
		t.Fatalf("restored %+v", b)
	}
}

// The inbox file Studio writes reads back as a prompt request.
func TestInboxReadsAPromptRequest(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	b, _ := json.Marshal(map[string]any{"prompt": "hi", "dir": "/x", "mcpConfig": "/x/m.json", "build": true})
	if err := os.WriteFile(inboxPath(), b, 0o644); err != nil {
		t.Fatal(err)
	}
	r, ok := readInbox()
	if !ok || r.Prompt != "hi" || r.Dir != "/x" || r.MCPConfig != "/x/m.json" || !r.Build {
		t.Fatalf("read %+v %v", r, ok)
	}
	if _, err := os.Stat(inboxPath()); !os.IsNotExist(err) {
		t.Fatal("the request should be taken out of the inbox")
	}
}
