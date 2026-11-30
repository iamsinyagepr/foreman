package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Question cards. When the agent calls AskUserQuestion, the CLI asks for
// permission like any other tool (can_use_tool). Instead of a permission
// card the tab shows the questions one at a time:
//
//	1-9 / click   pick an option (several, for a pick-any question)
//	↑ ↓ enter     move and choose
//	o             type your own answer in the message box
//	esc           skip: the agent carries on without an answer
//
// The answers go back as the tool's input ("answers": {question: answer}),
// which is how the CLI hands them to the agent. An MCP server asking for
// input (elicit.go) uses the same card, one field per question.

type option struct {
	Label       string `json:"label"`
	Description string `json:"description"`
	val         any    // what an MCP form sends for it
	open        string // a link to open instead of answering
}

type question struct {
	Question    string   `json:"question"`
	Header      string   `json:"header"`
	MultiSelect bool     `json:"multiSelect"`
	Options     []option `json:"options"`

	// MCP form fields only.
	Field    string // the property the answer goes in
	Kind     string // string, number or integer, for a typed answer
	Required bool
	Default  string
	NoOther  bool // no "type your own answer"
}

// typed says whether the question only takes a typed answer.
func (q question) typed() bool { return len(q.Options) == 0 }

// skipVal marks "leave blank" on an optional MCP field.
type skipVal struct{}

// questionState is an AskUserQuestion request (or MCP input request) being
// answered.
type questionState struct {
	Qs      []question
	idx     int
	cur     int // highlighted row; len(options) is "type your own"
	picked  map[int]bool
	typing  bool
	draft   string // what was in the message box before typing
	answers map[string]string
	values  map[string]any // MCP form content
	Elicit  *elicitation
}

func newQuestionState(qs []question) *questionState {
	return &questionState{Qs: qs, picked: map[int]bool{}, answers: map[string]string{}, values: map[string]any{}}
}

func parseQuestions(input json.RawMessage) *questionState {
	var in struct {
		Questions []question `json:"questions"`
	}
	if json.Unmarshal(input, &in) != nil || len(in.Questions) == 0 {
		return nil
	}
	return newQuestionState(in.Questions)
}

func (s *questionState) q() question { return s.Qs[s.idx] }

// rows is how many choice rows the current question has.
func (s *questionState) rows() int {
	q := s.q()
	if q.NoOther {
		return len(q.Options)
	}
	return len(q.Options) + 1
}

// question is the tab's waiting question card, if that's what is waiting.
func (a *Agent) question() *questionState {
	if len(a.Asks) == 0 || a.Asks[0].Q == nil {
		return nil
	}
	return a.Asks[0].Q
}

// showQuestion gets the current question ready: one that only takes a typed
// answer goes straight to the message box.
func (m *model) showQuestion(a *Agent) {
	if s := a.question(); s != nil && s.q().typed() && !s.typing {
		m.startTyping(a)
	}
}

// answerQuestion records the answer to the current question and moves on;
// after the last one the answers go back.
func (m *model) answerQuestion(a *Agent, label string, val any) {
	ask := a.Asks[0]
	s := ask.Q
	q := s.q()
	s.answers[q.Question] = label
	if _, skip := val.(skipVal); q.Field != "" && !skip {
		s.values[q.Field] = val
	}
	name := orDefault(q.Header, q.Question)
	if s.Elicit == nil || q.Field != "" {
		a.add(Line{Kind: "info", Text: "answered " + ansi.Truncate(name, 40, "…") + ": " + ansi.Truncate(label, 100, "…")})
	}
	s.idx, s.cur, s.picked = s.idx+1, 0, map[int]bool{}
	if s.idx < len(s.Qs) {
		a.dirty = true
		m.showQuestion(a)
		return
	}
	a.Asks = a.Asks[1:]
	if s.Elicit != nil {
		resp := map[string]any{"action": "accept"}
		if s.Elicit.Mode != "url" {
			resp["content"] = s.values
		}
		a.respond(ask.ReqID, resp)
		a.add(Line{Kind: "info", Text: "sent to " + s.Elicit.Server})
	} else {
		var in map[string]any
		_ = json.Unmarshal(ask.Input, &in)
		if in == nil {
			in = map[string]any{}
		}
		in["answers"] = s.answers
		a.respond(ask.ReqID, map[string]any{"behavior": "allow", "updatedInput": in})
	}
	if len(a.Asks) == 0 {
		a.Activity = "thinking"
	}
	a.dirty = true
	m.showQuestion(a)
}

// skipQuestions answers with nothing (an MCP request: declined); the turn
// carries on.
func (m *model) skipQuestions(a *Agent) {
	ask := a.Asks[0]
	s := ask.Q
	if s.typing {
		m.stopTyping(a)
	}
	a.Asks = a.Asks[1:]
	if s.Elicit != nil {
		a.respond(ask.ReqID, map[string]any{"action": "decline"})
		a.add(Line{Kind: "info", Text: "declined " + s.Elicit.Server + "'s request"})
	} else {
		a.respond(ask.ReqID, map[string]any{"behavior": "deny", "message": "The user skipped the question without answering. Carry on with your best judgement and say what you assumed, or ask again in plain text if you can't."})
		a.add(Line{Kind: "info", Text: "question skipped"})
	}
	if len(a.Asks) == 0 {
		a.Activity = "thinking"
	}
	a.dirty = true
	m.showQuestion(a)
}

// chooseOption picks row i of the current question (toggles it, for a
// pick-any question). The row after the options types an answer.
func (m *model) chooseOption(a *Agent, i int) {
	s := a.question()
	q := s.q()
	switch {
	case i == len(q.Options) && !q.NoOther:
		m.startTyping(a)
	case i < 0 || i >= len(q.Options):
	case q.Options[i].open != "":
		if err := openURL(q.Options[i].open); err != nil {
			m.note("couldn't open the browser: " + err.Error())
		} else {
			m.note("opened " + ansi.Truncate(q.Options[i].open, 60, "…") + " · come back and say when you're done")
		}
	case q.MultiSelect:
		s.cur = i
		s.picked[i] = !s.picked[i]
		a.dirty = true
	default:
		o := q.Options[i]
		m.answerQuestion(a, o.Label, orAny(o.val, o.Label))
	}
}

func orAny(v, d any) any {
	if v == nil {
		return d
	}
	return v
}

// confirmMulti sends the ticked options of a pick-any question.
func (m *model) confirmMulti(a *Agent) {
	s := a.question()
	q := s.q()
	var labels []string
	vals := []any{}
	for i, o := range q.Options {
		if s.picked[i] {
			labels = append(labels, o.Label)
			vals = append(vals, orAny(o.val, o.Label))
		}
	}
	if len(labels) == 0 && s.cur < len(q.Options) {
		o := q.Options[s.cur]
		labels, vals = []string{o.Label}, []any{orAny(o.val, o.Label)}
	}
	if len(labels) > 0 {
		m.answerQuestion(a, strings.Join(labels, ", "), vals)
	}
}

func (m *model) startTyping(a *Agent) {
	s := a.question()
	s.typing, s.draft = true, m.input.Value()
	m.input.Reset()
	if d := s.q().Default; d != "" {
		m.input.SetValue(d)
	}
	m.input.Focus()
	a.dirty = true
}

func (m *model) stopTyping(a *Agent) string {
	s := a.question()
	text := strings.TrimSpace(m.input.Value())
	s.typing = false
	m.input.SetValue(s.draft)
	s.draft = ""
	a.dirty = true
	return text
}

// typedValue turns a typed answer into what the question takes.
func typedValue(q question, text string) (any, string) {
	switch {
	case text == "" && q.Field != "" && !q.Required:
		return skipVal{}, ""
	case text == "":
		return nil, "type an answer, or esc to go back"
	case q.Kind == "integer":
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, "that needs a whole number"
		}
		return n, ""
	case q.Kind == "number":
		f, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, "that needs a number"
		}
		return f, ""
	}
	return text, ""
}

// onQuestionKey handles a key while a question card is showing.
func (m *model) onQuestionKey(a *Agent, k string) bool {
	s := a.question()
	q := s.q()
	if s.typing {
		switch k {
		case "enter":
			text := strings.TrimSpace(m.input.Value())
			val, problem := typedValue(q, text)
			if problem != "" {
				m.note(problem)
				return true
			}
			m.stopTyping(a)
			if _, skip := val.(skipVal); skip {
				text = "(left blank)"
			}
			m.answerQuestion(a, text, val)
		case "esc":
			m.stopTyping(a)
			if q.typed() { // nothing else to show: esc declines
				m.skipQuestions(a)
			}
		default:
			return false // typed into the message box
		}
		return true
	}
	n := s.rows()
	switch k {
	case "up", "k":
		s.cur = (s.cur + n - 1) % n
	case "down", "j", "tab":
		s.cur = (s.cur + 1) % n
	case " ", "space":
		if q.MultiSelect && s.cur < len(q.Options) {
			s.picked[s.cur] = !s.picked[s.cur]
		} else {
			m.chooseOption(a, s.cur)
		}
	case "enter":
		if q.MultiSelect && s.cur < len(q.Options) {
			m.confirmMulti(a)
		} else {
			m.chooseOption(a, s.cur)
		}
	case "o", "O":
		if !q.NoOther {
			m.startTyping(a)
		}
	case "esc":
		m.skipQuestions(a)
		if s.Elicit != nil {
			m.note("declined · " + a.Name + " carries on")
		} else {
			m.note("question skipped · " + a.Name + " carries on")
		}
	default:
		if len(k) == 1 && k[0] >= '1' && k[0] <= '9' && int(k[0]-'1') < len(q.Options) {
			m.chooseOption(a, int(k[0]-'1'))
			break
		}
		return true // the card has the keyboard; nothing else to do
	}
	a.dirty = true
	return true
}

// ---- drawing -------------------------------------------------------------

func (m *model) questionCard(a *Agent) string {
	s := a.question()
	label := "Question"
	if s.Elicit != nil {
		label = "MCP · " + s.Elicit.Server
	}
	title := sAccent.Bold(true).Render(fmt.Sprintf("%s · %d %s", label, m.tabIndex(a)+1, a.Name))
	foot := ""
	if len(s.Qs) > 1 {
		foot = sDim.Render(fmt.Sprintf("%d of %d", s.idx+1, len(s.Qs)))
	}
	if s.typing {
		rows := m.questionHead(a)
		rows = append(rows, m.input.View())
		hint := "enter send · esc back to the options"
		if s.q().typed() {
			hint = "enter send · esc decline"
			if s.Elicit == nil {
				hint = "enter send · esc skip"
			}
		}
		if q := s.q(); q.Field != "" && !q.Required {
			hint = "enter send (empty leaves it blank) · " + strings.SplitN(hint, " · ", 2)[1]
		}
		return card(title, sDim.Render(hint), strings.Join(rows, "\n"), m.w, m.questionH(a), cAccent)
	}
	rows := m.questionRows(a)
	return card(title, foot, strings.Join(rows, "\n"), m.w, len(rows)+2, cAccent)
}

// questionH is the card's height, for bottomH.
func (m *model) questionH(a *Agent) int {
	if a.question().typing {
		return len(m.questionHead(a)) + m.input.Height() + 2
	}
	return len(m.questionRows(a)) + 2
}

// questionHead is the top of the card: what's asked.
func (m *model) questionHead(a *Agent) []string {
	s := a.question()
	q := s.q()
	inner := m.w - 4
	head := sAccent.Bold(true).Render("? " + orDefault(q.Header, "question"))
	switch {
	case q.MultiSelect:
		head += sDim.Render(" · pick any, then enter")
	case q.Required:
		head += sDim.Render(" · required")
	}
	rows := []string{head}
	clip := func(text string, n int) []string {
		ls := wrap(text, inner-2)
		if len(ls) > n {
			ls = append(ls[:n-1], ansi.Truncate(strings.Join(ls[n-1:], " "), inner-2, "…"))
		}
		return ls
	}
	if s.Elicit != nil && s.Elicit.Message != "" {
		for _, l := range clip(s.Elicit.Message, 3) {
			rows = append(rows, "  "+sText.Render(l))
		}
	}
	if q.Question != "" {
		for _, l := range clip(q.Question, 4) {
			rows = append(rows, "  "+sStrong.Render(l))
		}
	}
	return rows
}

func (m *model) questionRows(a *Agent) []string {
	s := a.question()
	q := s.q()
	inner := m.w - 4
	rows := m.questionHead(a)
	for i, o := range q.Options {
		rows = append(rows, m.optionRow(s, i, o.Label, o.Description, inner))
	}
	if !q.NoOther {
		other := "type your own answer"
		if q.typed() {
			other = "type the answer"
		}
		rows = append(rows, m.optionRow(s, len(q.Options), other, "", inner))
	}
	rows = append(rows, "")
	return append(rows, strings.Join(questionHints(s), "  "))
}

func (m *model) optionRow(s *questionState, i int, label, desc string, inner int) string {
	mark := "  "
	if i == s.cur {
		mark = sAccent.Render("› ")
	}
	key := fmt.Sprint(i + 1)
	if i == len(s.q().Options) {
		key = "o"
	}
	box := ""
	if s.q().MultiSelect && key != "o" {
		box = "[ ] "
		if s.picked[i] {
			box = sGood.Render("[x] ")
		}
	}
	st := sText
	if i == s.cur {
		st = sStrong.Bold(true)
	}
	row := mark + sKey.Render(key) + " " + box + st.Render(label)
	if desc != "" {
		row += sDim.Render(" · " + desc)
	}
	return ansi.Truncate(row, inner, "…")
}

func questionHints(s *questionState) []string {
	q := s.q()
	var out []string
	if n := len(q.Options); n > 0 {
		pick := fmt.Sprintf("1-%d", n)
		if n == 1 {
			pick = "1"
		}
		what := "answer"
		if q.MultiSelect {
			what = "tick"
		}
		out = append(out, keyHint(pick, what), keyHint("↑↓", "move"))
	}
	if q.MultiSelect {
		out = append(out, keyHint("enter", "send ticked"))
	} else {
		out = append(out, keyHint("enter", "choose"))
	}
	if !q.NoOther {
		out = append(out, keyHint("o", "own answer"))
	}
	if s.Elicit != nil {
		return append(out, keyHint("esc", "decline"))
	}
	return append(out, keyHint("esc", "skip"))
}

// questionZones makes the choices clickable; y is the card's top row.
func (m *model) questionZones(a *Agent, y int) {
	s := a.question()
	if s.typing {
		return
	}
	// Rows: what's asked, the choices, a gap, keys.
	first := y + 1 + len(m.questionHead(a))
	for i := 0; i < s.rows(); i++ {
		i := i
		m.zone(first+i, 2, m.w-4, m.w-2, func() tea.Cmd {
			if a.question() != nil {
				m.chooseOption(a, i)
			}
			return m.tick()
		})
	}
}
