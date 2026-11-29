package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

// Putting foreman on PATH, so `foreman` works from any folder.
//
// The binary is copied to %LOCALAPPDATA%\Programs\foreman\foreman.exe (so a
// download named foreman-windows-amd64.exe still answers to `foreman`) and
// that folder is added to the user's PATH (HKCU\Environment, no admin needed).
// It happens on the first launch by itself; -install updates the copy and
// -uninstall takes it off PATH again (and stops the first-launch install).

func installDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, "AppData", "Local")
	}
	return filepath.Join(base, "Programs", "foreman")
}

func installedExe() string { return filepath.Join(installDir(), "foreman.exe") }

// optOutFile records -uninstall, so the next launch doesn't install again.
func optOutFile() string { return filepath.Join(dataDir(), "no-path") }

// autoInstall runs on every launch. It returns a note for the UI when it did
// something; failures are quiet, since this is a convenience.
func autoInstall() string {
	if _, err := os.Stat(optOutFile()); err == nil {
		return ""
	}
	self, err := os.Executable()
	if err != nil || isTempBuild(self) {
		return "" // `go run` and test binaries live in temp folders
	}
	dst := installedExe()
	if sameFile(self, dst) {
		return ensureOnPath()
	}
	st, err := os.Stat(dst)
	switch {
	case err != nil: // not installed yet
	case newer(self, st):
		// A newer download or build: refresh the copy on PATH. If that copy
		// is running in another window it can't be replaced; try next time.
	default:
		return ensureOnPath()
	}
	if copyFile(self, dst) != nil {
		return ""
	}
	if n := ensureOnPath(); n != "" {
		return n
	}
	if err != nil {
		return "foreman is installed: type foreman in any new terminal"
	}
	return "updated the foreman on PATH to this version"
}

// install is -install: copy (or refresh) and put on PATH, reporting each step.
func install() error {
	_ = os.Remove(optOutFile())
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dst := installedExe()
	if !sameFile(self, dst) {
		if err := copyFile(self, dst); err != nil {
			return fmt.Errorf("copy to %s: %w (close any foreman windows and try again)", dst, err)
		}
		fmt.Println("copied to", dst)
	}
	if n := ensureOnPath(); n != "" {
		fmt.Println(n)
	} else {
		fmt.Println(installDir(), "is already on PATH")
	}
	fmt.Println("open a new terminal and type: foreman   (or foreman <folder>)")
	return nil
}

// uninstall is -uninstall: off PATH, the copy removed, and no auto-install.
func uninstall() error {
	dir := installDir()
	k, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	cur, typ, err := k.GetStringValue("Path")
	if err == nil {
		var keep []string
		for _, p := range strings.Split(cur, ";") {
			if p != "" && !samePath(p, dir) {
				keep = append(keep, p)
			}
		}
		if err := setPath(k, strings.Join(keep, ";"), typ); err != nil {
			return err
		}
		fmt.Println("removed", dir, "from PATH")
	}
	if self, _ := os.Executable(); !sameFile(self, installedExe()) {
		if os.Remove(installedExe()) == nil {
			fmt.Println("deleted", installedExe())
		}
	} else {
		fmt.Println("this is the installed copy, so it stays:", installedExe())
	}
	_ = os.MkdirAll(dataDir(), 0o755)
	_ = os.WriteFile(optOutFile(), []byte("foreman -install puts it back on PATH\n"), 0o644)
	return nil
}

// ensureOnPath adds installDir to the user's PATH if it isn't there yet.
func ensureOnPath() string {
	dir := installDir()
	k, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	cur, typ, err := k.GetStringValue("Path")
	if err != nil && err != registry.ErrNotExist {
		return ""
	}
	for _, p := range strings.Split(cur, ";") {
		if samePath(p, dir) {
			return ""
		}
	}
	next := dir
	if strings.TrimRight(cur, ";") != "" {
		next = strings.TrimRight(cur, ";") + ";" + dir
	}
	if typ == 0 {
		typ = registry.EXPAND_SZ
	}
	if setPath(k, next, typ) != nil {
		return ""
	}
	return "added foreman to PATH: type foreman in any new terminal"
}

func setPath(k registry.Key, v string, typ uint32) error {
	var err error
	if typ == registry.SZ {
		err = k.SetStringValue("Path", v)
	} else {
		err = k.SetExpandStringValue("Path", v)
	}
	if err == nil {
		broadcastEnvChange()
	}
	return err
}

// broadcastEnvChange tells Explorer (and so new terminals) that PATH changed.
func broadcastEnvChange() {
	env, _ := syscall.UTF16PtrFromString("Environment")
	user32.NewProc("SendMessageTimeoutW").Call(0xffff, 0x001A, 0, uintptr(unsafe.Pointer(env)), 0x0002, 2000, 0) // HWND_BROADCAST, WM_SETTINGCHANGE, SMTO_ABORTIFHUNG
}

func samePath(a, b string) bool {
	a = os.ExpandEnv(strings.ReplaceAll(strings.TrimSpace(a), "%LOCALAPPDATA%", os.Getenv("LOCALAPPDATA")))
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func sameFile(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

func newer(self string, installed os.FileInfo) bool {
	st, err := os.Stat(self)
	return err == nil && st.ModTime().After(installed.ModTime())
}

func isTempBuild(exe string) bool {
	tmp := filepath.Clean(os.TempDir())
	return strings.HasPrefix(strings.ToLower(filepath.Clean(exe)), strings.ToLower(tmp)+string(filepath.Separator)) ||
		strings.Contains(strings.ToLower(exe), `\go-build`)
}

// copyFile writes src to dst through a temp file, so a failed copy never
// leaves a broken foreman.exe behind.
func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
