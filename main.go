// foreman: a light terminal UI that runs several Claude Code agents
// in tabs, tracks each one's stage and plan, and keeps a usage ledger.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

func main() {
	var cfg config
	noPlan := flag.Bool("no-plan", false, "don't ask agents to post a checklist plan (no extra system prompt)")
	flag.BoolVar(&cfg.fresh, "fresh", false, "ignore saved tabs and start with one empty tab")
	dir := flag.String("dir", "", "working directory for the first tab (default: current directory)")
	bin := flag.String("claude", "", "path to the claude executable (default: found on PATH)")
	prof := flag.String("profile", "", "which saved set of tabs to open (default: the first one no other window has open)")
	plain := flag.Bool("no-color", false, "draw without colors")
	open := flag.String("open", "", "open this file for editing (relative to -dir)")
	line := flag.Int("line", 0, "with -open: the line to put the cursor on")
	project := flag.Bool("project", false, "keep this folder's tabs in their own profile, named after the folder")
	doInstall := flag.Bool("install", false, "put foreman on PATH (or update the copy there) so it runs from any folder, then exit")
	doUninstall := flag.Bool("uninstall", false, "take foreman off PATH and stop it adding itself on launch, then exit")
	doUpdate := flag.Bool("update", false, "download and install the latest release, then exit")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("foreman v" + appVersion)
		return
	}
	if *doUpdate {
		cleanOldBinary()
		if err := updateNow(); err != nil {
			fmt.Fprintln(os.Stderr, "foreman: update:", err)
			os.Exit(1)
		}
		return
	}

	if *doInstall || *doUninstall {
		run := install
		if *doUninstall {
			run = uninstall
		}
		if err := run(); err != nil {
			fmt.Fprintln(os.Stderr, "foreman:", err)
			os.Exit(1)
		}
		return
	}
	// foreman <folder> is the same as foreman -dir <folder>.
	if *dir == "" && flag.NArg() > 0 {
		*dir = flag.Arg(0)
	}

	// Colors are the point of this UI, so an inherited NO_COLOR (Claude Code
	// sets it for its own child processes) shouldn't switch them off; use
	// -no-color for that. Windows 10's console handles 24-bit color.
	if *plain {
		lipgloss.SetColorProfile(termenv.Ascii)
	} else {
		lipgloss.SetColorProfile(termenv.TrueColor)
	}
	lipgloss.SetHasDarkBackground(true)
	cfg.planPrompt = !*noPlan

	cfg.startDir, _ = os.Getwd()
	if *dir != "" {
		if d, err := filepath.Abs(*dir); err == nil {
			cfg.startDir = d
		}
	}

	if *bin != "" {
		claudePath = *bin
	} else if p, err := exec.LookPath("claude"); err == nil {
		claudePath = p
	} else {
		fmt.Fprintln(os.Stderr, "foreman: can't find the claude CLI on PATH (install Claude Code, or pass -claude <path>)")
		os.Exit(1)
	}

	migrateDataDir() // the data folder from before the rename, if it's still there
	cleanOldBinary() // what the last update set aside

	explicit := false
	flag.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == "profile" })
	want := *prof
	if *project && !explicit {
		want = profileName(filepath.Base(cfg.startDir))
	}
	pr, err := pickProfile(want, explicit)
	if err != nil {
		fmt.Fprintln(os.Stderr, "foreman:", err)
		os.Exit(1)
	}
	profile = pr

	m := newModel(cfg)
	if n := autoInstall(); n != "" {
		m.note(n)
	}
	m.restoreIcon = setWindowIcon() // put back by shutdown, on every way out
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	m.send = p.Send
	if *open != "" {
		path := *open
		if !filepath.IsAbs(path) {
			path = filepath.Join(cfg.startDir, path)
		}
		if err := m.openFile(path, cfg.startDir); err != nil {
			m.note(err.Error())
		} else if *line > 0 {
			m.cur().Edit.Goto(*line-1, 0)
		}
	}
	_, err = p.Run()
	m.shutdown()
	if err != nil {
		fmt.Fprintln(os.Stderr, "foreman:", err)
		os.Exit(1)
	}
	if m.upd.restart {
		os.Exit(relaunch())
	}
}

// relaunch starts the (just updated) binary in this window with the same
// arguments, and returns its exit code.
func relaunch() int {
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "foreman: restart:", err)
		return 1
	}
	// The same arguments, less -fresh: the point is to come back to these tabs.
	var args []string
	for _, a := range os.Args[1:] {
		if t := strings.TrimLeft(a, "-"); t != "fresh" && !strings.HasPrefix(t, "fresh=") {
			args = append(args, a)
		}
	}
	c := exec.Command(self, args...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		if x, ok := err.(*exec.ExitError); ok {
			return x.ExitCode()
		}
		fmt.Fprintln(os.Stderr, "foreman: restart:", err)
		return 1
	}
	return 0
}
