package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLimitBlock(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	hour := now.Add(time.Hour).Unix()
	day := now.Add(24 * time.Hour).Unix()

	if u, _ := limitBlock(map[string]RateWindow{"five_hour": {Utilization: 0.97, ResetsAt: hour}}, now); !u.IsZero() {
		t.Fatalf("97%% should not block, got %v", u)
	}
	u, why := limitBlock(map[string]RateWindow{"five_hour": {Utilization: 0.98, ResetsAt: hour}}, now)
	if !u.Equal(time.Unix(hour, 0).Add(wakeMargin)) || why != "5h limit at 98%" {
		t.Fatalf("98%% should block until the reset: %v %q", u, why)
	}
	// A reading from before its window reset says nothing about now.
	if u, _ := limitBlock(map[string]RateWindow{"five_hour": {Utilization: 0.99, ResetsAt: now.Add(-time.Minute).Unix()}}, now); !u.IsZero() {
		t.Fatalf("a reset window should not block, got %v", u)
	}
	// Both spent: sleep until the later one resets.
	u, why = limitBlock(map[string]RateWindow{
		"five_hour": {Utilization: 0.99, ResetsAt: hour},
		"seven_day": {Utilization: 0.985, ResetsAt: day},
	}, now)
	if !u.Equal(time.Unix(day, 0).Add(wakeMargin)) || why != "week limit at 99%" {
		t.Fatalf("got %v %q", u, why)
	}
	// Rejected with no reset time: retry later.
	if u, _ := limitBlock(map[string]RateWindow{"five_hour": {Utilization: 0.5, Status: "rejected"}}, now); !u.Equal(now.Add(retryAfter)) {
		t.Fatalf("rejected should retry after %v, got %v", retryAfter, u)
	}
}

func TestLimitError(t *testing.T) {
	ok, at := limitError("Claude AI usage limit reached|1800003600")
	if !ok || !at.Equal(time.Unix(1_800_003_600, 0).Add(wakeMargin)) {
		t.Fatalf("got %v %v", ok, at)
	}
	if ok, at := limitError("You've hit your limit · resets 3pm"); !ok || !at.IsZero() {
		t.Fatalf("got %v %v", ok, at)
	}
	if ok, _ := limitError("permission denied for Bash"); ok {
		t.Fatal("not a limit error")
	}
}

// A running turn that reads 98% stops, sleeps until the reset, queues what
// is sent meanwhile, wakes on time with the continue prompt, and a restart
// in between keeps the sleep.
func TestSleepOnLimitAndWake(t *testing.T) {
	os.Setenv("FOREMAN_HOME", t.TempDir())
	was := claudePath
	claudePath = "foreman-test-no-such-claude" // waking must not start a real claude
	defer func() { claudePath = was }()

	m := newModel(config{startDir: t.TempDir(), fresh: true})
	m.resize(140, 40)
	a := m.cur()
	a.Status, a.gen = stRunning, 1

	reset := time.Now().Add(2 * time.Hour).Unix()
	var ev rawEvent
	raw := fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"unifiedWindows":{"five_hour":{"utilization":0.985,"resetsAt":%d,"status":"allowed_warning"}}}}`, reset)
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatal(err)
	}
	m.Update(agentEventMsg{agent: a, gen: 1, ev: ev})
	if a.StopNote != "sleep" {
		t.Fatalf("the turn should be stopped to sleep, StopNote=%q", a.StopNote)
	}
	m.Update(agentDoneMsg{agent: a, gen: 1, err: fmt.Errorf("killed")})
	want := time.Unix(reset, 0).Add(wakeMargin)
	if !a.sleeping() || !a.SleepUntil.Equal(want) || a.SleepPrompt != continuePrompt || a.Status != stIdle {
		t.Fatalf("should sleep until %v: %v %q status=%d", want, a.SleepUntil, a.SleepPrompt, a.Status)
	}
	if !strings.Contains(m.View(), "sleeping") {
		t.Fatal("the screen should say the tab is sleeping")
	}

	m.submit(a, "and then add tests")
	if len(a.Queue) != 1 || a.running() {
		t.Fatalf("a message sent while asleep should queue, queue=%v", a.Queue)
	}

	// Waking before the reset does nothing.
	m.wakeDue()
	if !a.sleeping() {
		t.Fatal("woke early")
	}

	// The sleep survives a restart.
	m.save()
	m2 := newModel(config{startDir: m.cfg.startDir})
	if b := m2.cur(); !b.sleeping() || !b.SleepUntil.Equal(want) {
		t.Fatalf("sleep lost on reload: %v", b.SleepUntil)
	}

	// The reset comes: wake and send the continue prompt.
	a.SleepUntil = time.Now().Add(-time.Second)
	m.limits["five_hour"] = RateWindow{Utilization: 0.985, ResetsAt: time.Now().Add(-2 * time.Minute).Unix()}
	m.wakeDue()
	if a.sleeping() {
		t.Fatal("should have woken")
	}
	last := a.Lines[len(a.Lines)-1]
	if last.Kind != "err" || !strings.Contains(last.Text, "could not start claude") {
		t.Fatalf("waking should start the continue turn, last line %+v", last)
	}

	// Sending while the limit is spent sleeps instead of starting.
	b := m.cur()
	b.Status = stIdle
	m.limits["five_hour"] = RateWindow{Utilization: 0.99, ResetsAt: reset}
	m.run(b, "start something", true)
	if !b.sleeping() || b.SleepPrompt != "start something" {
		t.Fatalf("should wait for the reset to send, got %v %q", b.SleepUntil, b.SleepPrompt)
	}
	m.cancelSleep(b)
	if b.sleeping() {
		t.Fatal("esc should cancel the sleep")
	}
}
