package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Updates. A goroutine asks GitHub for the latest release at launch and
// every few hours. When it's newer than this build, an "update" button shows
// beside the name in the header: clicking it (or /update) downloads that
// release's .exe for this machine, checks it against the release's
// SHA256SUMS.txt, and swaps it in for the running one (Windows lets a
// running .exe be renamed, not overwritten). The button then reads
// "restart": clicking it saves the tabs, quits, and starts the new version
// in the same window.

// appVersion is this build's version; scripts/release.ps1 checks that it
// matches the tag being released. (A var so a test build can pose as an
// older one: -ldflags "-X main.appVersion=0.1.0".)
var appVersion = "0.3.1"

const (
	releaseRepo    = "iamsinyagepr/foreman"
	updateInterval = 6 * time.Hour
)

const (
	updNone        = iota
	updAvailable   // a newer release exists
	updDownloading // fetching and checking it
	updReady       // swapped in: restart to use it
	updFailed      // the last attempt failed (the button retries)
)

type updateState struct {
	state   int
	latest  string // e.g. "0.2.2"
	err     string
	btnX0   int // where the header drew the button, for clicks
	btnX1   int
	restart bool // quit and start the new binary (main does it)
}

type updateCheckMsg struct {
	latest string
	err    error
}

type updateTickMsg struct{}

type updateDoneMsg struct{ err error }

var updateHTTP = &http.Client{Timeout: 5 * time.Minute}

// updatesSupported: releases carry Windows builds only, and a binary from
// `go run` or a test lives in a temp folder and shouldn't replace itself.
func updatesSupported() bool {
	if runtime.GOOS != "windows" || os.Getenv("FOREMAN_NO_UPDATE") != "" {
		return false
	}
	self, err := os.Executable()
	return err == nil && !isTempBuild(self)
}

func checkUpdate() tea.Cmd {
	return func() tea.Msg { return latestRelease() }
}

func latestRelease() updateCheckMsg {
	req, _ := http.NewRequest("GET", "https://api.github.com/repos/"+releaseRepo+"/releases/latest", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "foreman-updater")
	c := &http.Client{Timeout: 20 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return updateCheckMsg{err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return updateCheckMsg{err: fmt.Errorf("GitHub: %s", resp.Status)}
	}
	var rel struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return updateCheckMsg{err: err}
	}
	return updateCheckMsg{latest: strings.TrimPrefix(rel.Tag, "v")}
}

// updateNow is -update: the same download and swap, from the command line.
func updateNow() error {
	if runtime.GOOS != "windows" {
		return fmt.Errorf("-update is Windows only: pull and rebuild instead")
	}
	r := latestRelease()
	if r.err != nil {
		return r.err
	}
	if !newerVersion(r.latest, appVersion) {
		fmt.Println("foreman v" + appVersion + " is the latest")
		return nil
	}
	fmt.Println("updating foreman v" + appVersion + " → v" + r.latest + "…")
	if err := installRelease("v" + r.latest); err != nil {
		return err
	}
	fmt.Println("done: foreman v" + r.latest + " is installed")
	return nil
}

func updateTick() tea.Cmd {
	return tea.Tick(updateInterval, func(time.Time) tea.Msg { return updateTickMsg{} })
}

// newerVersion reports whether a (like "0.10.0") is later than b.
func newerVersion(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x > y
		}
	}
	return false
}

func (m *model) onUpdateCheck(msg updateCheckMsg) {
	if msg.err != nil || msg.latest == "" {
		return // offline or rate-limited: try again at the next check
	}
	u := &m.upd
	if u.state == updDownloading || u.state == updReady {
		return
	}
	if newerVersion(msg.latest, appVersion) {
		if u.state != updAvailable || u.latest != msg.latest {
			m.flash, m.flashStyle, m.flashAt = fmt.Sprintf("foreman v%s is available · click update in the header, or /update", msg.latest), sGood, time.Now()
		}
		u.state, u.latest, u.err = updAvailable, msg.latest, ""
	}
}

// pressUpdate is the button (or /update): download, or restart once ready.
func (m *model) pressUpdate() tea.Cmd {
	u := &m.upd
	switch u.state {
	case updAvailable, updFailed:
		if u.latest == "" {
			m.note("no update found yet")
			return nil
		}
		u.state, u.err = updDownloading, ""
		m.note(fmt.Sprintf("downloading foreman v%s…", u.latest))
		tag := "v" + u.latest
		return tea.Batch(func() tea.Msg { return updateDoneMsg{err: installRelease(tag)} }, m.tick())
	case updReady:
		if m.anyRunning() {
			m.note("agents are running: wait for them (or esc) before restarting")
			return nil
		}
		if d := m.dirtyFiles(); len(d) > 0 {
			m.note("save " + strings.Join(d, ", ") + " before restarting")
			return nil
		}
		u.restart = true
		m.shutdown()
		return tea.Quit
	case updDownloading:
		m.note("still downloading the update")
	default:
		m.note("foreman v" + appVersion + " is the latest")
		if updatesSupported() {
			return checkUpdate()
		}
	}
	return nil
}

func (m *model) onUpdateDone(msg updateDoneMsg) {
	u := &m.upd
	if msg.err != nil {
		u.state, u.err = updFailed, msg.err.Error()
		m.note("update failed: " + u.err + " · click update to try again")
		return
	}
	u.state = updReady
	m.flash, m.flashStyle, m.flashAt = fmt.Sprintf("foreman v%s is installed · click restart in the header to switch to it", u.latest), sGood, time.Now()
}

// updateButton is the header's button for the current state ("" for none).
func (m *model) updateButton() string {
	u := m.upd
	switch u.state {
	case updAvailable:
		return sTabOn.Background(cAccent).Render("↑ update v" + u.latest)
	case updDownloading:
		return sWarn.Bold(true).Render(spinner[m.spin%len(spinner)] + " updating to v" + u.latest)
	case updReady:
		return sTabOn.Background(cOffset).Render("↻ restart for v" + u.latest)
	case updFailed:
		return sTabOn.Background(cDanger).Render("× update failed · retry")
	}
	return ""
}

// installRelease downloads tag's .exe for this machine, checks its SHA-256
// against the release's SHA256SUMS.txt, and puts it in place of the running
// binary, then refreshes the copy on PATH if that's a different file.
func installRelease(tag string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if s, err := filepath.EvalSymlinks(self); err == nil {
		self = s
	}
	asset := "foreman-windows-" + runtime.GOARCH + ".exe"
	base := "https://github.com/" + releaseRepo + "/releases/download/" + tag + "/"

	sums, err := fetch(base + "SHA256SUMS.txt")
	if err != nil {
		return err
	}
	want := ""
	sc := bufio.NewScanner(strings.NewReader(string(sums)))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && f[1] == asset {
			want = strings.ToLower(f[0])
		}
	}
	if want == "" {
		return fmt.Errorf("%s has no %s", tag, asset)
	}

	newPath := self + ".new"
	if err := download(base+asset, newPath, want); err != nil {
		return err
	}
	oldPath := self + ".old"
	_ = os.Remove(oldPath) // left by the last update; fails harmlessly if still running
	if err := os.Rename(self, oldPath); err != nil {
		os.Remove(newPath)
		return fmt.Errorf("can't move the running foreman aside: %w", err)
	}
	if err := os.Rename(newPath, self); err != nil {
		_ = os.Rename(oldPath, self) // put the old one back
		os.Remove(newPath)
		return err
	}
	if dst := installedExe(); fileExists(dst) && !sameFile(self, dst) {
		_ = copyFile(self, dst) // in use by another window: it updates on a later launch
	}
	return nil
}

func fetch(url string) ([]byte, error) {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", "foreman-updater")
	resp, err := updateHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", filepath.Base(url), resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

// download saves url to path if its SHA-256 is want, and removes it if not.
func download(url, path, want string) error {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", "foreman-updater")
	resp, err := updateHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s: %s", filepath.Base(url), resp.Status)
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, 200<<20))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && hex.EncodeToString(h.Sum(nil)) != want {
		err = fmt.Errorf("the download didn't match its checksum")
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

// cleanOldBinary removes what the last update set aside, once it has exited.
func cleanOldBinary() {
	if self, err := os.Executable(); err == nil {
		_ = os.Remove(self + ".old")
	}
}
