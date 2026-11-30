package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestLooksMultiStep(t *testing.T) {
	yes := []string{
		"Update the header to use the new logo, and add a pricing link to the footer",
		"Please do these:\n- restyle the nav bar\n- fix the footer copyright year",
		"Make the cart button blue. Also rename the checkout page to Payment.",
	}
	no := []string{
		"fix the typo in the README",
		"why does the build fail on Windows?",
		"Update the header so the logo and the title line up on small screens",
		"/model opus",
	}
	for _, s := range yes {
		if !looksMultiStep(s) {
			t.Errorf("should look multi-step: %q", s)
		}
	}
	for _, s := range no {
		if looksMultiStep(s) {
			t.Errorf("shouldn't look multi-step: %q", s)
		}
	}
}

const twoTasks = "```foreman-split\n[" +
	`{"title": "header", "files": ["a.txt"], "prompt": "change a"},` +
	`{"title": "footer", "files": ["b.txt"], "prompt": "change b"}` + "]\n```"

// reply ends the running turn with the agent's reply.
func reply(m *model, a *Agent, text string) {
	a.add(Line{Kind: "ai", Text: text})
	a.Status = stRunning
	m.Update(agentDoneMsg{agent: a, gen: a.gen})
}

func press(m *model, k string) {
	switch k {
	case "enter":
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	case "esc":
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	default:
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
	}
}

// While implementing, a message with several parts is checked first, and
// the card offers the split.
func TestOfferWhileImplementing(t *testing.T) {
	m, a, _, prompts := splitRepo(t)
	task := "Update the header in a.txt, and add a footer line to b.txt"
	m.input.SetValue(task)
	press(m, "enter")
	if !a.splitting || len(*prompts) != 1 || !strings.Contains((*prompts)[0], "Here is the user's next task") || a.turnMode() != "plan" {
		t.Fatalf("no read-only split check: splitting=%v prompts=%v", a.splitting, *prompts)
	}
	reply(m, a, twoTasks)
	if len(a.offer) != 2 || a.Split != nil {
		t.Fatalf("offer: %+v", a.offer)
	}
	for _, l := range a.Lines {
		if strings.Contains(l.Text, "foreman-split") {
			t.Fatal("the raw block stays in the transcript")
		}
	}
	screen := ansi.Strip(m.View())
	if !strings.Contains(screen, "Parallel · 1 app") || !strings.Contains(screen, "1 header") || !strings.Contains(screen, "run in 2 parallel workers") {
		t.Fatalf("no card:\n%s", screen)
	}
	press(m, "p")
	if a.Split == nil || len(a.Split.Workers) != 2 || len(a.offer) != 0 {
		t.Fatalf("p didn't split: %v", a.Lines[len(a.Lines)-1].Text)
	}
	m.later = m.cancelSplit(a)
}

// enter on the card runs the message in the tab after all.
func TestOfferRunHere(t *testing.T) {
	m, a, _, prompts := splitRepo(t)
	task := "Update the header in a.txt, and add a footer line to b.txt"
	m.submit(a, task)
	reply(m, a, twoTasks)
	*prompts = nil
	press(m, "enter")
	if len(*prompts) != 1 || !strings.HasSuffix((*prompts)[0], task) || len(a.offer) != 0 || a.Split != nil {
		t.Fatalf("enter should run it here: %v", *prompts)
	}
}

// One piece of work runs straight after the check, and NO_SPLIT doesn't
// show up in the transcript.
func TestNoSplitRunsIt(t *testing.T) {
	m, a, _, prompts := splitRepo(t)
	task := "Rename the helper in a.txt, then update its callers in a.txt"
	m.submit(a, task)
	*prompts = nil
	reply(m, a, "NO_SPLIT")
	if len(*prompts) != 1 || !strings.HasSuffix((*prompts)[0], task) || len(a.offer) != 0 {
		t.Fatalf("should just run: %v", *prompts)
	}
	for _, l := range a.Lines {
		if l.Text == "NO_SPLIT" {
			t.Fatal("NO_SPLIT left in the transcript")
		}
	}

	// /parallel off: no check at all.
	m.splitCmd(a, "off")
	a.Status = stIdle
	*prompts = nil
	m.submit(a, task)
	if len(*prompts) != 1 || !strings.HasSuffix((*prompts)[0], task) || a.splitting {
		t.Fatalf("with offers off it should run directly: %v", *prompts)
	}
}

// A planning turn is asked to mark parallel parts; a plan that has them
// comes back with the card, and enter implements it here.
func TestOfferAfterPlan(t *testing.T) {
	m, a, _, prompts := splitRepo(t)
	a.Phase, a.SessionID = phasePlan, ""
	m.submit(a, "make the header and footer changes")
	if !a.offerSplits || !strings.Contains(strings.Join(a.args(false), " "), "foreman-split") {
		t.Fatal("the planning turn isn't asked to mark parallel parts")
	}
	reply(m, a, "Plan:\n- [ ] change a\n- [ ] change b\n\n"+twoTasks)
	if !a.planReady || len(a.offer) != 2 || a.offerText != "" {
		t.Fatalf("no offer after the plan: ready=%v offer=%+v", a.planReady, a.offer)
	}
	*prompts = nil
	press(m, "enter")
	if len(*prompts) != 1 || !strings.HasSuffix((*prompts)[0], implementPrompt) {
		t.Fatalf("enter should implement: %v", *prompts)
	}

	// esc puts the card away; the plan can still be implemented.
	a.Status = stIdle
	a.Phase, a.planReady = phasePlan, false
	m.submit(a, "plan it again")
	reply(m, a, "Plan:\n- [ ] change a\n- [ ] change b\n\n"+twoTasks)
	press(m, "esc")
	if len(a.offer) != 0 || !a.planReady {
		t.Fatalf("esc: offer=%v ready=%v", a.offer, a.planReady)
	}
}
