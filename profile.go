package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// A profile is one window's set of tabs. Each running window holds a lock on
// its profile, so two windows never overwrite each other's saved tabs. The
// usage ledger is shared by all profiles.
var profile string // "" is the default profile

func statePath() string {
	if profile == "" {
		return filepath.Join(dataDir(), "state.json")
	}
	return filepath.Join(dataDir(), "state-"+profile+".json")
}

func lockPath(p string) string {
	return filepath.Join(dataDir(), "profile-"+orDefault(p, "default")+".lock")
}

// lockProfile claims p for this process. It fails if a live process holds it.
func lockProfile(p string) error {
	if err := os.MkdirAll(dataDir(), 0o755); err != nil {
		return err
	}
	if b, err := os.ReadFile(lockPath(p)); err == nil {
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid != os.Getpid() && processAlive(pid) {
			return fmt.Errorf("profile %q is open in another window (pid %d)", orDefault(p, "default"), pid)
		}
	}
	return os.WriteFile(lockPath(p), []byte(strconv.Itoa(os.Getpid())), 0o644)
}

func unlockProfile() { _ = os.Remove(lockPath(profile)) }

// pickProfile returns want if given, otherwise the first free profile:
// the default, then "2", "3", …
func pickProfile(want string, explicit bool) (string, error) {
	if explicit {
		return want, lockProfile(want)
	}
	if lockProfile(want) == nil {
		return want, nil
	}
	for i := 2; i < 100; i++ {
		p := strconv.Itoa(i)
		if want != "" {
			p = want + "-" + p
		}
		if lockProfile(p) == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("no free profile")
}

// profileName turns a folder name into a profile name safe for a file name.
func profileName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteRune('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func appTitle() string {
	if profile == "" {
		return "foreman"
	}
	return "foreman " + profile
}
