package main

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Sleeping on the plan's limits. Every turn streams the plan's 5-hour and
// weekly utilization. Once either reaches sleepAt (or the CLI says it is
// already rejecting), a running turn is stopped before it hits the wall, and
// the tab sleeps until that window resets. Then it resumes the same session
// with continuePrompt, and any messages queued meanwhile run after it.
//
// The "timer" is the tab's SleepUntil, checked by the once-a-second inbox
// tick rather than a long Go timer, so it survives the computer sleeping and
// the app restarting (SleepUntil is saved with the tab).

const (
	sleepAt = 0.98

	// wakeMargin is added to a window's reset time, so the first turn after
	// waking doesn't land on the old window.
	wakeMargin = time.Minute

	// retryAfter is how long to sleep when a limit is hit but no reset time
	// was reported. The next turn's reading decides whether to sleep again.
	retryAfter = 15 * time.Minute

	continuePrompt = "The plan's usage limit has reset. Carry on with the task from exactly where you stopped: " +
		"the previous turn was cut short, so check the state of the last step before continuing it."
)

// limitBlock says until when the plan's limits stop new work, and why, or
// a zero time if they allow it now. A window whose reset time has passed is
// ignored: its reading is from before the reset.
func limitBlock(limits map[string]RateWindow, now time.Time) (until time.Time, why string) {
	for _, k := range sortedKeys(limits) {
		w := limits[k]
		if w.Utilization < sleepAt && w.Status != "rejected" {
			continue
		}
		at := now.Add(retryAfter)
		if w.ResetsAt > 0 {
			reset := time.Unix(w.ResetsAt, 0)
			if !reset.After(now) {
				continue
			}
			at = reset.Add(wakeMargin)
		}
		if at.After(until) {
			until, why = at, fmt.Sprintf("%s limit at %s", limitLabel(k), fmtPct(w.Utilization))
		}
	}
	return until, why
}

func sortedKeys(m map[string]RateWindow) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

var limitTextRe = regexp.MustCompile(`(?i)(usage limit|rate limit|hit your limit|limit reached|limit will reset)`)
var limitResetRe = regexp.MustCompile(`\|(\d{10})\b`)

// limitError reports whether a failed turn's message is the plan's limit,
// and the reset time if the message carries one ("…limit reached|1767225600").
func limitError(text string) (bool, time.Time) {
	if !limitTextRe.MatchString(text) {
		return false, time.Time{}
	}
	if mm := limitResetRe.FindStringSubmatch(text); mm != nil {
		if n, err := strconv.ParseInt(mm[1], 10, 64); err == nil {
			return true, time.Unix(n, 0).Add(wakeMargin)
		}
	}
	return true, time.Time{}
}

func (a *Agent) sleeping() bool { return !a.SleepUntil.IsZero() }

// sleepLabel is "until 15:04 · in 2h14m" (or a weekday when it's not today).
func sleepLabel(t time.Time) string {
	at := t.Format("15:04")
	if y1, d1 := t.YearDay(), time.Now().YearDay(); y1 != d1 || t.Year() != time.Now().Year() {
		at = t.Format("Mon 15:04")
	}
	return "until " + at + " · in " + fmtDur(max(0, time.Until(t)))
}

// sleep puts a tab to sleep until the limits reset; prompt is sent on waking.
func (m *model) sleep(a *Agent, until time.Time, why, prompt string) {
	a.Status = stIdle
	a.SleepUntil, a.SleepWhy, a.SleepPrompt = until, why, prompt
	a.Activity = ""
	a.add(Line{Kind: "info", Text: fmt.Sprintf("%s · sleeping %s, then continuing · esc cancels, /wake continues now", why, sleepLabel(until))})
	if !m.visible(a) {
		a.Unread = true
	}
	m.note(fmt.Sprintf("%s is sleeping: %s", a.Name, why))
	m.save()
}

// wake ends a tab's sleep and sends what it was waiting to send.
func (m *model) wake(a *Agent, early bool) tea.Cmd {
	prompt := orDefault(a.SleepPrompt, continuePrompt)
	a.SleepUntil, a.SleepWhy, a.SleepPrompt = time.Time{}, "", ""
	text := "usage limit reset · continuing"
	if early {
		text = "woken early · continuing"
	}
	a.add(Line{Kind: "info", Text: text})
	if early {
		return m.runNow(a, prompt, false)
	}
	return m.run(a, prompt, false)
}

// cancelSleep ends a sleep without sending anything.
func (m *model) cancelSleep(a *Agent) {
	a.SleepUntil, a.SleepWhy, a.SleepPrompt = time.Time{}, "", ""
	a.Queue = nil
	a.add(Line{Kind: "info", Text: "sleep cancelled · send a message to carry on"})
	m.save()
}

// wakeDue wakes every tab whose reset time has come.
func (m *model) wakeDue() tea.Cmd {
	var cmds []tea.Cmd
	now := time.Now()
	for _, t := range m.tabs {
		if t.sleeping() && !now.Before(t.SleepUntil) {
			cmds = append(cmds, m.wake(t, false))
		}
	}
	return tea.Batch(cmds...)
}

// checkLimits stops every running turn once the limits say to sleep. The
// limits are the plan's, shared by every tab, so one reading covers all.
func (m *model) checkLimits() tea.Cmd {
	until, why := limitBlock(m.limits, time.Now())
	if until.IsZero() {
		return nil
	}
	for _, t := range m.tabs {
		if t.running() && t.StopNote == "" {
			t.StopNote = "sleep"
			t.sleepUntil, t.sleepWhy = until, why
			t.kill()
		}
	}
	return m.tick()
}
