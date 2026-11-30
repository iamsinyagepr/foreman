package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

const elicitForm = `{"type":"control_request","request_id":"e-1","request":{"subtype":"elicitation","mcp_server_name":"github",` +
	`"message":"Where should the issue go?","mode":"form","requested_schema":{"type":"object","properties":{` +
	`"repo":{"type":"string","title":"Repository","enum":["web","api"],"enumNames":["Web app","API"]},` +
	`"urgent":{"type":"boolean","title":"Urgent"},` +
	`"points":{"type":"integer","title":"Story points","description":"1 to 8"},` +
	`"note":{"type":"string","title":"Note"}},"required":["repo","points"]},` +
	`"property_order":["repo","urgent","points","note"]}}`

func TestElicitationForm(t *testing.T) {
	m, a, in := questionTab(t)
	feed(t, m, a, elicitForm)
	out := ansi.Strip(m.View())
	for _, want := range []string{"MCP · github", "Where should the issue go?", "Repository · required", "Web app", "API", "1 of 4", "esc  decline"} {
		if !strings.Contains(out, want) {
			t.Errorf("card missing %q\n%s", want, out)
		}
	}
	qkey(m, "2") // API
	if !strings.Contains(ansi.Strip(m.View()), "leave blank") {
		t.Fatal("an optional choice should offer to leave it blank")
	}
	qkey(m, "1") // urgent: yes
	// A number is typed straight into the message box, and checked.
	if s := a.question(); s == nil || !s.typing {
		t.Fatal("a typed field should go straight to the message box")
	}
	for _, r := range "lots" {
		qkey(m, string(r))
	}
	qkey(m, "enter")
	if a.question().idx != 2 {
		t.Fatal("a non-number was accepted")
	}
	m.input.Reset()
	qkey(m, "5")
	qkey(m, "enter")
	qkey(m, "enter") // the note, optional: left blank
	r := lastResponse(t, in)
	c, _ := r["content"].(map[string]any)
	if r["action"] != "accept" || c["repo"] != "api" || c["urgent"] != true || c["points"] != float64(5) || len(c) != 3 || len(a.Asks) != 0 {
		t.Fatalf("response: %v", r)
	}

	// esc declines.
	feed(t, m, a, strings.Replace(elicitForm, "e-1", "e-2", 1))
	qkey(m, "esc")
	if r := lastResponse(t, in); r["action"] != "decline" || len(a.Asks) != 0 {
		t.Fatalf("decline: %v", r)
	}
}

func TestElicitationURL(t *testing.T) {
	m, a, in := questionTab(t)
	var opened string
	was := openURL
	openURL = func(u string) error { opened = u; return nil }
	defer func() { openURL = was }()
	feed(t, m, a, `{"type":"control_request","request_id":"e-3","request":{"subtype":"elicitation","mcp_server_name":"linear","message":"Sign in to Linear","mode":"url","url":"https://linear.app/oauth?x=1","elicitation_id":"el-1"}}`)
	if !strings.Contains(ansi.Strip(m.View()), "https://linear.app/oauth") {
		t.Fatalf("no link:\n%s", ansi.Strip(m.View()))
	}
	y := -1
	for i, l := range strings.Split(ansi.Strip(m.View()), "\n") {
		if strings.Contains(l, "open it in the browser") {
			y = i
		}
	}
	clickText(t, m, y, "open it in the browser")
	if opened != "https://linear.app/oauth?x=1" || in.Len() != 0 {
		t.Fatalf("opened %q, answered %q", opened, in.String())
	}
	qkey(m, "2")
	if r := lastResponse(t, in); r["action"] != "accept" || r["content"] != nil {
		t.Fatalf("done: %v", r)
	}
}
