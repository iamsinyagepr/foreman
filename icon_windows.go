package main

import (
	"bytes"
	_ "embed"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// The app's icon (assets/icon.ico, drawn by assets/make-icon.ps1), set on
// the console window while the app runs: Windows otherwise shows Command
// Prompt's icon in the title bar and taskbar.
//
// The same icon is built into the .exe (what Explorer and shortcuts show)
// from rsrc_windows_*.syso, which `go generate` makes:
//
//go:generate go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -ico assets/icon.ico -o rsrc_windows_amd64.syso
//go:generate go run github.com/akavel/rsrc@v0.10.2 -arch arm64 -ico assets/icon.ico -o rsrc_windows_arm64.syso
//go:embed assets/icon.ico
var iconICO []byte

var (
	user32icons                  = syscall.NewLazyDLL("user32.dll")
	loadImage                    = user32icons.NewProc("LoadImageW")
	sendMessage                  = user32icons.NewProc("SendMessageW")
	getSystemMetrics             = user32icons.NewProc("GetSystemMetrics")
	destroyIcon                  = user32icons.NewProc("DestroyIcon")
	wmGetIcon, wmSetIcon uintptr = 0x7F, 0x80
)

// setWindowIcon puts the icon on this console window and returns what puts
// the window's own icon back.
func setWindowIcon() func() {
	h, _, _ := getConsoleWindow.Call()
	if h == 0 || len(iconICO) == 0 {
		return func() {}
	}
	// LoadImage reads icons from files: keep a copy in the data folder.
	path := filepath.Join(dataDir(), "icon.ico")
	if old, err := os.ReadFile(path); err != nil || !bytes.Equal(old, iconICO) {
		_ = os.MkdirAll(dataDir(), 0o755)
		if os.WriteFile(path, iconICO, 0o644) != nil {
			return func() {}
		}
	}
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return func() {}
	}
	load := func(metricX uintptr) uintptr {
		size, _, _ := getSystemMetrics.Call(metricX)
		icon, _, _ := loadImage.Call(0, uintptr(unsafe.Pointer(p)), 1 /* IMAGE_ICON */, size, size, 0x10 /* LR_LOADFROMFILE */)
		return icon
	}
	big, small := load(11 /* SM_CXICON */), load(49 /* SM_CXSMICON */)
	if big == 0 && small == 0 {
		return func() {}
	}
	oldBig, _, _ := sendMessage.Call(h, wmGetIcon, 1, 0)
	oldSmall, _, _ := sendMessage.Call(h, wmGetIcon, 0, 0)
	if big != 0 {
		sendMessage.Call(h, wmSetIcon, 1, big)
	}
	if small != 0 {
		sendMessage.Call(h, wmSetIcon, 0, small)
	}
	return func() {
		sendMessage.Call(h, wmSetIcon, 1, oldBig)
		sendMessage.Call(h, wmSetIcon, 0, oldSmall)
		for _, i := range []uintptr{big, small} {
			if i != 0 {
				destroyIcon.Call(i)
			}
		}
	}
}
