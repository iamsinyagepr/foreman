package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The data folder from before the rename (~/.upskale-agents) is used until
// it can be moved, then moved to ~/.foreman once, keeping what was in it.
func TestDataDirMovesFromTheOldName(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	t.Setenv("HOME", home)        // and everywhere else
	t.Setenv("FOREMAN_HOME", "")
	t.Setenv("UPSKALE_AGENTS_HOME", "")

	old := filepath.Join(home, ".upskale-agents")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "usage.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if dataDir() != old {
		t.Fatalf("before the move the old folder should be used, got %s", dataDir())
	}
	// A request left in the old folder (by duet) is still picked up.
	if err := os.WriteFile(filepath.Join(old, filepath.Base(inboxPath())), []byte(`{"open":"a.go","line":3}`), 0o644); err != nil {
		t.Fatal(err)
	}

	migrateDataDir()
	dir := filepath.Join(home, ".foreman")
	if dataDir() != dir {
		t.Fatalf("after the move: %s", dataDir())
	}
	if _, err := os.Stat(filepath.Join(dir, "usage.jsonl")); err != nil {
		t.Fatal("the usage log didn't move")
	}
	if _, err := os.Stat(old); err == nil {
		t.Fatal("the old folder should be gone")
	}
	// The moved request is in the new folder now; a fresh one in the old
	// folder, from a program that only knows the old name, still arrives.
	if r, ok := readInbox(); !ok || r.Open != "a.go" {
		t.Fatalf("moved inbox request: %+v %v", r, ok)
	}
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, filepath.Base(inboxPath())), []byte(`{"open":"b.go"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if r, ok := readInbox(); !ok || r.Open != "b.go" {
		t.Fatalf("old-folder inbox request: %+v %v", r, ok)
	}
	if dataDir() != dir {
		t.Fatal("the old folder reappearing shouldn't take over again")
	}

	// FOREMAN_HOME, then the old UPSKALE_AGENTS_HOME, override it.
	t.Setenv("UPSKALE_AGENTS_HOME", filepath.Join(home, "legacy"))
	if dataDir() != filepath.Join(home, "legacy") {
		t.Fatal("UPSKALE_AGENTS_HOME should still work")
	}
	t.Setenv("FOREMAN_HOME", filepath.Join(home, "custom"))
	if dataDir() != filepath.Join(home, "custom") {
		t.Fatal("FOREMAN_HOME should win")
	}
}
