//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// hideWindow puts the child in its own process group so kill reaches its tools.
func hideWindow(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	return err == nil && p.Signal(syscall.Signal(0)) == nil
}

// raiseWindow can't reach the terminal window from here: the terminal app owns it.
func raiseWindow() {}

// setWindowIcon: the terminal app owns its window's icon elsewhere.
func setWindowIcon() func() { return func() {} }
