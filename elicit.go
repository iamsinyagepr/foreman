package main

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"runtime"
	"sort"
	"strings"
)

// MCP input requests ("elicitation"). An MCP server can ask the user for
// something mid-turn: a few form fields (requested_schema, a flat JSON
// schema), or to finish something on a web page (mode "url"). The CLI sends
// it as an elicitation control_request and waits for
// {action: accept|decline|cancel, content}. It shows on the question card
// (question.go), one field at a time:
//
//	a choice (enum, oneOf, boolean)   1-9 / click, like a question
//	a list of choices (array)         tick several, then enter
//	text or a number                  typed straight into the message box
//	an optional field                 "leave blank" (or enter on nothing)
//	esc                               decline: the server gets no answer
//
// A url request offers to open the page, and "I've finished there" accepts.

type elicitation struct {
	Server  string
	Message string
	Mode    string
	URL     string
}

type fieldSchema struct {
	Type        string        `json:"type"`
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Enum        []any         `json:"enum"`
	EnumNames   []string      `json:"enumNames"`
	OneOf       []constChoice `json:"oneOf"`
	AnyOf       []constChoice `json:"anyOf"`
	Default     any           `json:"default"`
	Items       *fieldSchema  `json:"items"`
}

type constChoice struct {
	Const any    `json:"const"`
	Title string `json:"title"`
}

// choices are a field's fixed values, if it has them.
func (f *fieldSchema) choices() []option {
	var out []option
	for i, v := range f.Enum {
		label := fmt.Sprint(v)
		if i < len(f.EnumNames) && f.EnumNames[i] != "" {
			label = f.EnumNames[i]
		}
		out = append(out, option{Label: label, val: v})
	}
	for _, c := range append(f.OneOf, f.AnyOf...) {
		if c.Const != nil {
			out = append(out, option{Label: orDefault(c.Title, fmt.Sprint(c.Const)), val: c.Const})
		}
	}
	return out
}

// parseElicitation turns an elicitation request into question-card
// questions; nil if there's nothing it could ask.
func parseElicitation(r *ctrlRequest) *questionState {
	e := &elicitation{Server: orDefault(r.MCPServer, "an MCP server"), Message: r.Message, Mode: r.Mode, URL: r.URL}
	if e.Mode == "url" || (e.URL != "" && len(r.Schema) == 0) {
		e.Mode = "url"
		if e.URL == "" {
			return nil
		}
		s := newQuestionState([]question{{Header: "open a page", Question: e.URL, NoOther: true, Options: []option{
			{Label: "open it in the browser", open: e.URL},
			{Label: "I've finished there", val: true},
		}}})
		s.Elicit = e
		return s
	}
	var schema struct {
		Properties map[string]*fieldSchema `json:"properties"`
		Required   []string                `json:"required"`
	}
	if len(r.Schema) > 0 && json.Unmarshal(r.Schema, &schema) != nil {
		return nil
	}
	names := r.Order
	if len(names) != len(schema.Properties) {
		names = names[:0:0]
		for k := range schema.Properties {
			names = append(names, k)
		}
		sort.Strings(names)
	}
	var qs []question
	for _, name := range names {
		f := schema.Properties[name]
		if f == nil {
			continue
		}
		q := question{Field: name, Header: orDefault(f.Title, name), Question: f.Description, Required: contains(schema.Required, name), NoOther: true}
		switch {
		case f.Type == "boolean":
			q.Options = []option{{Label: "yes", val: true}, {Label: "no", val: false}}
		case f.Type == "array" && f.Items != nil:
			q.Options, q.MultiSelect = f.Items.choices(), true
		default:
			q.Options = f.choices()
		}
		if len(q.Options) == 0 { // typed
			q.Kind, q.NoOther = f.Type, false
			if f.Default != nil {
				q.Default = fmt.Sprint(f.Default)
			}
		} else if !q.Required && !q.MultiSelect {
			q.Options = append(q.Options, option{Label: "leave blank", val: skipVal{}})
		}
		qs = append(qs, q)
	}
	if len(qs) == 0 { // a plain confirmation
		qs = []question{{Header: "confirm", NoOther: true, Options: []option{{Label: "accept", val: true}}}}
	}
	s := newQuestionState(qs)
	s.Elicit = e
	return s
}

// openURL opens a link in the default browser; tests swap it.
var openURL = func(u string) error {
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return fmt.Errorf("not a web link: %s", u)
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	case "darwin":
		cmd = exec.Command("open", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	return cmd.Start()
}
