package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// A language server that answers initialize, then floods diagnostics and
// never reads its input again: the old client blocked the UI forever.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_LSP") == "1" {
		buf := make([]byte, 4096)
		n, _ := os.Stdin.Read(buf) // the initialize request
		_ = n
		reply := `{"jsonrpc":"2.0","id":0,"result":{"capabilities":{}}}`
		fmt.Printf("Content-Length: %d\r\n\r\n%s", len(reply), reply)
		msg := strings.Repeat("x", 8000)
		for i := 0; i < 400; i++ {
			body := fmt.Sprintf(`{"jsonrpc":"2.0","method":"textDocument/publishDiagnostics","params":{"uri":"file:///x","diagnostics":[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"message":"%s"}]}}`, msg)
			fmt.Printf("Content-Length: %d\r\n\r\n%s", len(body), body)
		}
		time.Sleep(time.Hour)
		return
	}
	os.Exit(m.Run())
}

func TestEditingNeverWaitsOnLanguageServer(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	self, _ := os.Executable()
	os.Setenv("FAKE_LSP", "1")
	defer os.Unsetenv("FAKE_LSP")

	msgs := make(chan tea.Msg) // unbuffered, like the program: a reader blocks until the UI takes it
	c := startLSP(serverSpec{lang: "test", cmd: []string{self}}, t.TempDir(), func(x tea.Msg) { msgs <- x })
	defer c.close()
	<-msgs // initialized

	// The UI loop: 300 edits of a 100 KB file, without reading the
	// server's flood. Each must return at once.
	big := strings.Repeat("line of text\n", 8000)
	done := make(chan struct{})
	go func() {
		for i := 0; i < 300; i++ {
			c.didChange("x.txt", big+fmt.Sprint(i), i)
		}
		c.complete("x.txt", 0, 0)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the UI blocked writing to the language server")
	}
}
