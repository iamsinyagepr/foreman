package main

import (
	"os/exec"
	"syscall"
)

// hideWindow stops child processes from flashing a console window.
func hideWindow(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

func processAlive(pid int) bool {
	h, err := syscall.OpenProcess(0x1000, false, uint32(pid)) // PROCESS_QUERY_LIMITED_INFORMATION
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if syscall.GetExitCodeProcess(h, &code) != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

var (
	user32           = syscall.NewLazyDLL("user32.dll")
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	getConsoleWindow = kernel32.NewProc("GetConsoleWindow")
	showWindow       = user32.NewProc("ShowWindow")
	setForeground    = user32.NewProc("SetForegroundWindow")
	keybdEvent       = user32.NewProc("keybd_event")
	flashWindow      = user32.NewProc("FlashWindow")
)

// raiseWindow brings this console window to the front. Windows only lets
// the foreground app do that, so a tap of Alt (which lifts the restriction)
// goes first; if it's still refused, the taskbar button flashes.
func raiseWindow() {
	h, _, _ := getConsoleWindow.Call()
	if h == 0 {
		return
	}
	showWindow.Call(h, 9)               // SW_RESTORE
	keybdEvent.Call(0x12, 0, 0, 0)      // Alt down
	keybdEvent.Call(0x12, 0, 0x0002, 0) // Alt up
	if ok, _, _ := setForeground.Call(h); ok == 0 {
		flashWindow.Call(h, 1)
	}
}
