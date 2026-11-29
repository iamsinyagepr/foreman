//go:build !windows

package main

import "errors"

// On other systems, put the binary somewhere on PATH yourself
// (e.g. go build -o ~/.local/bin/foreman .).

func autoInstall() string { return "" }

func install() error {
	return errors.New("-install is Windows only: copy foreman into a folder on your PATH")
}

func uninstall() error { return errors.New("-uninstall is Windows only") }

func installedExe() string           { return "" }
func isTempBuild(string) bool        { return true }
func sameFile(a, b string) bool      { return a == b }
func copyFile(src, dst string) error { return errors.New("not supported") }
