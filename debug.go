package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// debugf appends to <data dir>/debug.log when FOREMAN_DEBUG (or the older
// UPSKALE_AGENTS_DEBUG) is set.
func debugf(format string, args ...any) {
	if os.Getenv("FOREMAN_DEBUG") == "" && os.Getenv("UPSKALE_AGENTS_DEBUG") == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(dataDir(), "debug.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s "+format+"\n", append([]any{time.Now().Format("15:04:05.000")}, args...)...)
}
