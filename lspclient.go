package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
)

// A small Language Server Protocol client: enough for completion and
// diagnostics. One server runs per (project root, language).

type serverSpec struct {
	lang string
	cmd  []string
}

// serverFor names the language server for a file, if one is installed.
func serverFor(path, root string) (serverSpec, bool) {
	ext := strings.ToLower(filepath.Ext(path))
	var lang string
	var candidates [][]string
	switch ext {
	case ".duet", ".flx", ".cdsl":
		lang = "duet"
		candidates = [][]string{
			{filepath.Join(root, "node_modules", ".bin", "duet.cmd"), "lsp"},
			{filepath.Join(root, "node_modules", ".bin", "duet"), "lsp"},
			{"duet", "lsp"}, {"flux", "lsp"},
		}
	case ".go":
		lang, candidates = "go", [][]string{{"gopls"}}
	case ".dart":
		lang, candidates = "dart", [][]string{{"dart", "language-server", "--protocol=lsp"}}
	case ".ts", ".tsx", ".js", ".jsx", ".mjs":
		lang, candidates = "typescript", [][]string{{"typescript-language-server", "--stdio"}}
	case ".py":
		lang, candidates = "python", [][]string{{"pyright-langserver", "--stdio"}, {"pylsp"}}
	default:
		return serverSpec{}, false
	}
	for _, c := range candidates {
		if filepath.IsAbs(c[0]) {
			if _, err := os.Stat(c[0]); err == nil {
				return serverSpec{lang, c}, true
			}
			continue
		}
		if p, err := exec.LookPath(c[0]); err == nil {
			return serverSpec{lang, append([]string{p}, c[1:]...)}, true
		}
	}
	return serverSpec{lang: lang}, false
}

func fileURI(path string) string {
	abs, _ := filepath.Abs(path)
	p := filepath.ToSlash(abs)
	if runtime.GOOS == "windows" {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

func uriPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return ""
	}
	p := u.Path
	if runtime.GOOS == "windows" {
		p = strings.TrimPrefix(p, "/")
	}
	return filepath.Clean(filepath.FromSlash(p))
}

type lspConn struct {
	spec    serverSpec
	root    string
	send    func(tea.Msg)
	mu      sync.Mutex
	in      io.WriteCloser
	cmd     *exec.Cmd
	nextID  int
	ready   bool
	queue   [][]byte
	pending map[int]string // request id -> file path
	dead    string
	trigger string // completion trigger characters

	canFormat  bool           // the server formats documents
	formatting map[int]string // format request id -> file path

	// Frames go out through one writer goroutine, so the UI never waits on
	// the server's stdin (which, while the server waits on us to read its
	// output, would deadlock). Back-to-back didChanges for a file collapse
	// into the newest.
	wmu     sync.Mutex
	wcond   *sync.Cond
	wq      [][]byte
	changes map[string][]byte
	order   []string
	closed  bool
}

type lspCompletionMsg struct {
	path  string
	id    int
	items []compItem
}

type lspDiagMsg struct {
	path  string
	diags []diag
}

type lspStatusMsg struct{ conn *lspConn }

type diag struct {
	line, col, endLine, endCol int
	severity                   int // 1 error, 2 warning, 3 info, 4 hint
	msg                        string
}

type compItem struct {
	label, detail, insert string
}

func startLSP(spec serverSpec, root string, send func(tea.Msg)) *lspConn {
	c := &lspConn{spec: spec, root: root, send: send, pending: map[int]string{}, changes: map[string][]byte{}}
	c.wcond = sync.NewCond(&c.wmu)
	cmd := exec.Command(spec.cmd[0], spec.cmd[1:]...)
	cmd.Dir = root
	hideWindow(cmd)
	in, err1 := cmd.StdinPipe()
	out, err2 := cmd.StdoutPipe()
	if err1 != nil || err2 != nil {
		c.dead = "could not start " + spec.cmd[0]
		return c
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		c.dead = err.Error()
		return c
	}
	c.cmd, c.in = cmd, in
	go c.read(out)
	go c.writer()
	init := map[string]any{
		"processId": os.Getpid(),
		"rootUri":   fileURI(root),
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"completion":         map[string]any{"completionItem": map[string]any{"snippetSupport": true}},
				"publishDiagnostics": map[string]any{},
				"synchronization":    map[string]any{"didSave": true},
			},
		},
		"workspaceFolders": []map[string]any{{"uri": fileURI(root), "name": filepath.Base(root)}},
	}
	c.write(c.frame(map[string]any{"jsonrpc": "2.0", "id": 0, "method": "initialize", "params": init}), true)
	c.nextID = 1
	return c
}

func (c *lspConn) frame(v any) []byte {
	b, _ := json.Marshal(v)
	return append([]byte(fmt.Sprintf("Content-Length: %d\r\n\r\n", len(b))), b...)
}

// write sends a frame, or holds it until initialize has been answered.
func (c *lspConn) write(b []byte, now bool) {
	c.mu.Lock()
	if c.in == nil {
		c.mu.Unlock()
		return
	}
	if !c.ready && !now {
		c.queue = append(c.queue, b)
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	c.enqueue(b)
}

// enqueue hands a frame to the writer, after any edits waiting before it.
func (c *lspConn) enqueue(b []byte) {
	c.wmu.Lock()
	for _, p := range c.order {
		c.wq = append(c.wq, c.changes[p])
		delete(c.changes, p)
	}
	c.order = c.order[:0]
	c.wq = append(c.wq, b)
	c.wcond.Signal()
	c.wmu.Unlock()
}

func (c *lspConn) writer() {
	for {
		c.wmu.Lock()
		for len(c.wq) == 0 && len(c.order) == 0 && !c.closed {
			c.wcond.Wait()
		}
		if c.closed && len(c.wq) == 0 && len(c.order) == 0 {
			c.wmu.Unlock()
			return
		}
		batch := c.wq
		for _, p := range c.order {
			batch = append(batch, c.changes[p])
			delete(c.changes, p)
		}
		c.wq, c.order = nil, c.order[:0]
		c.wmu.Unlock()
		for _, b := range batch {
			if _, err := c.in.Write(b); err != nil {
				c.mu.Lock()
				c.dead = err.Error()
				c.mu.Unlock()
				return
			}
		}
	}
}

func (c *lspConn) notify(method string, params any) {
	c.write(c.frame(map[string]any{"jsonrpc": "2.0", "method": method, "params": params}), false)
}

func (c *lspConn) didOpen(path, text string, version int) {
	c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{
		"uri": fileURI(path), "languageId": c.spec.lang, "version": version, "text": text}})
}

func (c *lspConn) didChange(path, text string, version int) {
	b := c.frame(map[string]any{"jsonrpc": "2.0", "method": "textDocument/didChange", "params": map[string]any{
		"textDocument":   map[string]any{"uri": fileURI(path), "version": version},
		"contentChanges": []map[string]any{{"text": text}}}})
	c.mu.Lock()
	ready := c.ready
	c.mu.Unlock()
	if !ready {
		c.write(b, false)
		return
	}
	c.wmu.Lock()
	if _, ok := c.changes[path]; !ok {
		c.order = append(c.order, path)
	}
	c.changes[path] = b
	c.wcond.Signal()
	c.wmu.Unlock()
}

func (c *lspConn) didSave(path string) {
	c.notify("textDocument/didSave", map[string]any{"textDocument": map[string]any{"uri": fileURI(path)}})
}

func (c *lspConn) complete(path string, line, col int) int {
	c.mu.Lock()
	id := c.nextID
	c.nextID++
	c.pending[id] = path
	c.mu.Unlock()
	c.write(c.frame(map[string]any{"jsonrpc": "2.0", "id": id, "method": "textDocument/completion", "params": map[string]any{
		"textDocument": map[string]any{"uri": fileURI(path)},
		"position":     map[string]any{"line": line, "character": col},
	}}), false)
	return id
}

func (c *lspConn) close() {
	if c.cmd == nil {
		return
	}
	c.write(c.frame(map[string]any{"jsonrpc": "2.0", "id": 999999, "method": "shutdown"}), false)
	c.notify("exit", nil)
	c.wmu.Lock()
	c.closed = true
	c.wcond.Signal()
	c.wmu.Unlock()
	c.mu.Lock()
	if c.in != nil {
		c.in.Close()
	}
	c.mu.Unlock()
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
}

func (c *lspConn) read(out io.Reader) {
	r := bufio.NewReaderSize(out, 1<<16)
	for {
		length := 0
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				c.mu.Lock()
				c.dead = "language server stopped"
				c.mu.Unlock()
				c.send(lspStatusMsg{c})
				return
			}
			line = strings.TrimSpace(line)
			if line == "" {
				break
			}
			if v, ok := strings.CutPrefix(line, "Content-Length:"); ok {
				length, _ = strconv.Atoi(strings.TrimSpace(v))
			}
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(r, body); err != nil {
			return
		}
		c.handle(body)
	}
}

func (c *lspConn) handle(body []byte) {
	var m struct {
		ID     *json.RawMessage `json:"id"`
		Method string           `json:"method"`
		Params json.RawMessage  `json:"params"`
		Result json.RawMessage  `json:"result"`
	}
	if json.Unmarshal(body, &m) != nil {
		return
	}
	if m.Method != "" {
		if m.ID != nil { // a request from the server: answer it so it doesn't wait
			c.write(c.frame(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": nil}), true)
		}
		if m.Method == "textDocument/publishDiagnostics" {
			var p struct {
				URI         string `json:"uri"`
				Diagnostics []struct {
					Range struct {
						Start struct{ Line, Character int } `json:"start"`
						End   struct{ Line, Character int } `json:"end"`
					} `json:"range"`
					Severity int    `json:"severity"`
					Message  string `json:"message"`
				} `json:"diagnostics"`
			}
			if json.Unmarshal(m.Params, &p) == nil {
				var ds []diag
				for _, d := range p.Diagnostics {
					sev := d.Severity
					if sev == 0 {
						sev = 1
					}
					ds = append(ds, diag{d.Range.Start.Line, d.Range.Start.Character, d.Range.End.Line, d.Range.End.Character, sev, d.Message})
				}
				c.send(lspDiagMsg{uriPath(p.URI), ds})
			}
		}
		return
	}
	if m.ID == nil {
		return
	}
	var id int
	if json.Unmarshal(*m.ID, &id) != nil {
		return
	}
	if id == 0 { // initialize answered
		var res struct {
			Capabilities struct {
				CompletionProvider struct {
					TriggerCharacters []string `json:"triggerCharacters"`
				} `json:"completionProvider"`
				DocumentFormattingProvider json.RawMessage `json:"documentFormattingProvider"` // true, or an options object
			} `json:"capabilities"`
		}
		_ = json.Unmarshal(m.Result, &res)
		c.mu.Lock()
		c.trigger = strings.Join(res.Capabilities.CompletionProvider.TriggerCharacters, "")
		f := strings.TrimSpace(string(res.Capabilities.DocumentFormattingProvider))
		c.canFormat = f != "" && f != "false" && f != "null"
		c.ready = true
		queued := c.queue
		c.queue = nil
		c.mu.Unlock()
		c.write(c.frame(map[string]any{"jsonrpc": "2.0", "method": "initialized", "params": map[string]any{}}), true)
		for _, b := range queued {
			c.write(b, true)
		}
		c.send(lspStatusMsg{c})
		return
	}
	c.mu.Lock()
	path, ok := c.pending[id]
	delete(c.pending, id)
	fpath, isFormat := c.formatting[id]
	delete(c.formatting, id)
	c.mu.Unlock()
	if isFormat {
		c.send(lspFormatMsg{path: fpath, id: id, edits: parseEdits(m.Result)})
		return
	}
	if !ok {
		return
	}
	c.send(lspCompletionMsg{path: path, id: id, items: parseCompletion(m.Result)})
}

// format asks the server to format path; the answer arrives as lspFormatMsg.
func (c *lspConn) format(path, indent string) int {
	c.mu.Lock()
	id := c.nextID
	c.nextID++
	if c.formatting == nil {
		c.formatting = map[int]string{}
	}
	c.formatting[id] = path
	c.mu.Unlock()
	tabSize, spaces := tabWidth, indent != "\t"
	if spaces {
		tabSize = len(indent)
	}
	c.write(c.frame(map[string]any{"jsonrpc": "2.0", "id": id, "method": "textDocument/formatting", "params": map[string]any{
		"textDocument": map[string]any{"uri": fileURI(path)},
		"options":      map[string]any{"tabSize": tabSize, "insertSpaces": spaces},
	}}), false)
	return id
}

func parseEdits(raw json.RawMessage) []textEdit {
	var list []struct {
		Range struct {
			Start struct{ Line, Character int } `json:"start"`
			End   struct{ Line, Character int } `json:"end"`
		} `json:"range"`
		NewText string `json:"newText"`
	}
	_ = json.Unmarshal(raw, &list)
	out := make([]textEdit, 0, len(list))
	for _, e := range list {
		out = append(out, textEdit{e.Range.Start.Line, e.Range.Start.Character, e.Range.End.Line, e.Range.End.Character, e.NewText})
	}
	return out
}

var snippetVar = regexp.MustCompile(`\$\{\d+:([^}]*)\}|\$\{\d+\}|\$\d+`)

func parseCompletion(raw json.RawMessage) []compItem {
	type item struct {
		Label      string `json:"label"`
		Detail     string `json:"detail"`
		InsertText string `json:"insertText"`
		SortText   string `json:"sortText"`
		TextEdit   *struct {
			NewText string `json:"newText"`
		} `json:"textEdit"`
	}
	var list []item
	if json.Unmarshal(raw, &list) != nil {
		var wrapped struct {
			Items []item `json:"items"`
		}
		if json.Unmarshal(raw, &wrapped) != nil {
			return nil
		}
		list = wrapped.Items
	}
	out := make([]compItem, 0, len(list))
	for _, it := range list {
		ins := it.InsertText
		if it.TextEdit != nil && it.TextEdit.NewText != "" {
			ins = it.TextEdit.NewText
		}
		if ins == "" {
			ins = it.Label
		}
		out = append(out, compItem{label: it.Label, detail: it.Detail, insert: ins})
	}
	return out
}

// expandSnippet turns "Text($1)" into "Text()" and where the cursor goes.
func expandSnippet(s string) (string, int) {
	cursor := -1
	var b strings.Builder
	last := 0
	for _, loc := range snippetVar.FindAllStringSubmatchIndex(s, -1) {
		b.WriteString(s[last:loc[0]])
		if cursor < 0 {
			cursor = len([]rune(b.String()))
		}
		if loc[2] >= 0 {
			b.WriteString(s[loc[2]:loc[3]])
		}
		last = loc[1]
	}
	b.WriteString(s[last:])
	out := b.String()
	if cursor < 0 {
		cursor = len([]rune(out))
	}
	return out, cursor
}
