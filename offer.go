package main

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Offering a split (see split.go) without being asked. A task with parts
// that could run side by side gets a card:
//
//	p      run them in parallel workers
//	enter  do it all in this tab
//	esc    not now
//
// The card comes up in two places:
//   - after planning: planning turns are asked to end a plan that has
//     independent parts with a foreman-split block, so the offer costs
//     nothing extra;
//   - for a message sent while implementing: if it looks like several
//     things at once (looksMultiStep), a short read-only turn decides
//     first. One piece of work just runs, as if nothing happened.
//
// /parallel off stops the offers (/parallel on brings them back); /parallel
// on its own still splits whenever asked.

const splitPlanInstruction = "If the plan has two or more substantial parts that separate agents could carry out at the same time, " +
	"each in its own copy of the repository, without changing the same code, end your reply with a block like this " +
	"(at most 4 tasks; each prompt must say everything an agent with none of this conversation needs, including how to check it):\n" +
	"```foreman-split\n[{\"title\": \"short name\", \"files\": [\"repo/relative/paths\"], \"prompt\": \"full instructions\"}]\n```\n" +
	"Leave the block out when the parts depend on each other, touch the same code, or are small enough to just do."

const splitCheckPrompt = "Here is the user's next task. Don't change anything yet. " +
	"If it has two or more substantial parts that separate agents could carry out at the same time, each in its own copy of this repository, " +
	"without changing the same code, reply with only this block (at most %d tasks; each prompt must say everything an agent with none " +
	"of this conversation needs, including how to check it):\n" +
	"```foreman-split\n[{\"title\": \"short name\", \"files\": [\"repo/relative/paths\"], \"prompt\": \"full instructions\"}]\n```\n" +
	"Otherwise (one piece of work, parts that depend on each other or touch the same code, or small enough to just do) reply with only: NO_SPLIT\n\n" +
	"The task:\n%s"

var (
	splitOnly  = regexp.MustCompile("(?s)```foreman-split[^\n]*\n.*?(?:```|$)")
	listItem   = regexp.MustCompile(`(?m)^\s*(?:[-*•]|\d+[.)])\s+\S`)
	clauseJoin = regexp.MustCompile(`(?i)(?:[.;]\s+|\n|,?\s+(?:and then|then|also|as well as|plus|and)\s+)(?:also\s+)?(?:add|update|change|make|fix|create|build|write|move|rename|remove|delete|refactor|implement|replace|redesign|restyle|convert|set up|hook up|wire)\b`)
)

// looksMultiStep is a cheap first guess at whether a message asks for
// several things; only then is the agent asked to split it.
func looksMultiStep(text string) bool {
	if len(text) < 40 || strings.HasPrefix(text, "/") {
		return false
	}
	return len(listItem.FindAllString(text, -1)) >= 2 || len(clauseJoin.FindAllString(text, -1)) >= 1
}

// gitRoot is asked on every turn here, and git is slow on Windows: a
// folder's answer is kept (a "not a repo" only briefly, for git init).
var gitRoots sync.Map // dir -> rootAnswer

type rootAnswer struct {
	root string
	at   time.Time
}

func cachedGitRoot(dir string) string {
	if v, ok := gitRoots.Load(dir); ok {
		r := v.(rootAnswer)
		if r.root != "" || time.Since(r.at) < 30*time.Second {
			return r.root
		}
	}
	r := gitRoot(dir)
	gitRoots.Store(dir, rootAnswer{r, time.Now()})
	return r
}

// canOffer says whether a's turns should look for a split to offer.
func (m *model) canOffer(a *Agent) bool {
	return !m.noAutoSplit && a.Parent == "" && a.Split == nil && !a.isFile() && cachedGitRoot(a.Cwd) != ""
}

// turnTasks is the split block of the turn that just ended, if it has one.
func turnTasks(a *Agent) []splitTask {
	var texts []string
	for i := len(a.Lines) - 1; i >= 0; i-- {
		l := a.Lines[i]
		if l.Kind == "you" {
			break
		}
		if l.Kind == "ai" && !l.Sub {
			texts = append([]string{l.Text}, texts...)
		}
	}
	all := strings.Join(texts, "\n")
	if !strings.Contains(all, "foreman-split") {
		return nil
	}
	tasks, err := parseSplit(all)
	if err != nil || len(tasks) < 2 {
		return nil
	}
	return tasks
}

// tidySplitReply takes the split block (or NO_SPLIT) out of the turn's
// replies once it has been read: the card shows it instead.
func tidySplitReply(a *Agent) {
	for i := len(a.Lines) - 1; i >= 0; i-- {
		l := &a.Lines[i]
		if l.Kind == "you" {
			break
		}
		if l.Kind != "ai" || l.Sub {
			continue
		}
		t := strings.TrimSpace(splitOnly.ReplaceAllString(l.Text, ""))
		if t == "NO_SPLIT" {
			t = ""
		}
		l.Text = t
	}
	kept := a.Lines[:0]
	for _, l := range a.Lines {
		if l.Kind == "ai" && l.Text == "" {
			continue
		}
		kept = append(kept, l)
	}
	a.Lines = kept
	a.dirty = true
}

// checkSplit sends text through the split check instead of running it.
func (m *model) checkSplit(a *Agent, text string) tea.Cmd {
	a.add(Line{Kind: "you", Text: text})
	a.add(Line{Kind: "info", Text: "this looks like several things at once · checking whether they can run in parallel (/parallel off stops this)"})
	a.splitting, a.splitWas, a.splitCheck = true, a.planReady, text
	return m.run(a, fmt.Sprintf(splitCheckPrompt, defaultWorkers, text), false)
}

// offerSplit shows the card for tasks; text is what enter runs in this tab
// ("" after a plan: implement it).
func (m *model) offerSplit(a *Agent, tasks []splitTask, text string) {
	a.offer, a.offerText = tasks, text
	a.dirty = true
	if !m.visible(a) || m.cur() != a {
		a.Unread = true
		m.note(fmt.Sprintf("%s %s can run in %d parallel workers · alt+%d", gAsk, a.Name, len(tasks), m.tabIndex(a)+1))
	}
}

// takeOffer answers the card: "parallel", "here" or "later".
func (m *model) takeOffer(a *Agent, how string) tea.Cmd {
	tasks, text := a.offer, a.offerText
	a.offer, a.offerText = nil, ""
	switch how {
	case "parallel":
		a.splitWas = a.planReady
		return m.startSplit(a, tasks)
	case "here":
		if text == "" {
			text = implementPrompt
		}
		a.add(Line{Kind: "info", Text: "running it all in this tab"})
		return m.runNow(a, text, false)
	}
	if text != "" {
		a.add(Line{Kind: "info", Text: "not run · send it again, or /parallel"})
	}
	return nil
}

func (m *model) offerCard(a *Agent) string {
	rows := m.offerRows(a)
	title := colored(cBlueHi()).Bold(true).Render(fmt.Sprintf("Parallel · %d %s", m.tabIndex(a)+1, a.Name))
	return card(title, "", strings.Join(rows, "\n"), m.w, len(rows)+2, cBlueHi())
}

func cBlueHi() lipgloss.Color { return lipgloss.Color("#4d8bf8") }

func (m *model) offerRows(a *Agent) []string {
	inner := m.w - 4
	rows := []string{colored(cBlueHi()).Bold(true).Render("⇉ "+fmt.Sprint(len(a.offer))+" parts can run at the same time") +
		sDim.Render(" · each in its own worker tab and git worktree, merged back when all are done")}
	for i, t := range a.offer {
		files := ""
		if len(t.Files) > 0 {
			files = " · " + strings.Join(t.Files, ", ")
		}
		rows = append(rows, "  "+sStrong.Render(fmt.Sprintf("%d %s", i+1, orDefault(t.Title, "task")))+sDim.Render(ansi.Truncate(files, max(5, inner-lipgloss.Width(t.Title)-6), "…")))
	}
	rows = append(rows, "")
	return append(rows, strings.Join(offerHints(a), "  "))
}

type offerKey struct{ k, what, how string }

func offerChoices(a *Agent) []offerKey {
	return []offerKey{
		{"p", fmt.Sprintf("run in %d parallel workers", len(a.offer)), "parallel"},
		{"enter", "do it all in this tab", "here"},
		{"esc", "not now", "later"},
	}
}

func offerHints(a *Agent) []string {
	var out []string
	for _, k := range offerChoices(a) {
		out = append(out, keyHint(k.k, k.what))
	}
	return out
}

// offerZones makes the card's choices clickable; y is the card's top row.
func (m *model) offerZones(a *Agent, y int) {
	row := y + len(m.offerRows(a))
	x := 2
	for _, k := range offerChoices(a) {
		w := lipgloss.Width(keyHint(k.k, k.what))
		how := k.how
		m.zone(row, x, w, m.w-2, func() tea.Cmd { return tea.Batch(m.takeOffer(a, how), m.tick()) })
		x += w + 2
	}
}

func (m *model) onOfferKey(a *Agent, s string) (tea.Cmd, bool) {
	if len(a.offer) == 0 {
		return nil, false
	}
	for _, k := range offerChoices(a) {
		if s == k.k || (k.k == "p" && s == "P") {
			return m.takeOffer(a, k.how), true
		}
	}
	return nil, false
}
