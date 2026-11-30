package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/term"
)

var permModes = []string{"default", "acceptEdits", "plan", "bypassPermissions"}

const (
	ovNone = iota
	ovNew
	ovUsage
	ovBoard
	ovHelp
	ovModel
	ovFiles
	ovTheme
	ovKeys
)

type config struct {
	startDir   string
	planPrompt bool
	fresh      bool
}

type model struct {
	cfg      config
	send     func(tea.Msg)
	tabs     []*Agent
	active   int
	limits   map[string]RateWindow
	ledger   []LedgerEntry
	w, h     int
	input    textarea.Model
	panes    []*Agent // what each pane shows; nil = empty pane
	focus    int      // pane holding the active tab
	layoutN  int      // number of panes, 1–4
	modelSel int
	themeSel int // the editor theme picker's row
	themeWas int // the theme before the picker opened (esc goes back to it)

	restoreIcon func() // gives the console window its own icon back

	palQuery    textinput.Model // the Shortcuts modal (palette.go)
	palSel      int
	palItems    []shortcut
	ctrlPending bool // a lone Ctrl press is waiting to see if a key follows
	ctrlSeq     int
	ctrlLast    time.Time // when the last lone Ctrl press arrived
	comboAt     time.Time // when the last ctrl+key shortcut arrived (Ctrl may still be held)

	lsps       map[string]*lspConn // per project root and language
	finder     textinput.Model
	finderRoot string
	finderAll  []string
	finderHits []string
	finderSel  int
	sidebar    bool
	overlay    int
	flash      string
	flashStyle lipgloss.Style
	flashAt    time.Time
	armQuit    bool
	armKill    bool
	spin       int
	ticking    bool

	// new-tab form
	form     []textinput.Model
	formMode int
	formFoc  int
	formErr  string

	boardSel int

	sel *textSel // the mouse selection (select.go)

	upd   updateState // the update button (update.go)
	later tea.Cmd     // a command's own follow-up, run after it returns

	zones []clickZone // clickable spots on the screen as last drawn (click.go)

	noAutoSplit bool // /parallel off (offer.go)
}

type tickMsg struct{}

func newModel(cfg config) *model {
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.Prompt = ""
	ta.CharLimit = 0
	ta.SetHeight(3)
	ta.FocusedStyle.CursorLine = sText
	ta.Cursor.SetMode(cursor.CursorBlink)
	ta.Cursor.BlinkSpeed = 530 * time.Millisecond
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("alt+enter", "ctrl+j"))
	ta.KeyMap.DeleteBeforeCursor = key.NewBinding(key.WithKeys("ctrl+k")) // ctrl+u opens usage
	ta.KeyMap.WordBackward = key.NewBinding(key.WithKeys("alt+b"))        // alt+←/→ switch tabs
	ta.KeyMap.WordForward = key.NewBinding(key.WithKeys("alt+f"))
	ta.KeyMap.DeleteWordBackward = key.NewBinding(key.WithKeys("alt+backspace"))
	ta.Focus()

	m := &model{cfg: cfg, input: ta, sidebar: true, limits: map[string]RateWindow{}, layoutN: 1, lsps: map[string]*lspConn{}}
	m.ledger = loadLedger()

	if !cfg.fresh {
		if s, err := loadState(); err == nil {
			for _, t := range s.Tabs {
				m.tabs = append(m.tabs, agentFromSaved(t))
			}
			m.active = s.Active
			if s.Limits != nil {
				m.limits = s.Limits
			}
			m.layoutN = max(1, s.Layout)
			m.noAutoSplit = s.NoAutoSplit
			if i := themeIndex(s.Theme); i >= 0 {
				activeTheme = i
			}
			for _, id := range s.Panes {
				var p *Agent
				for _, t := range m.tabs {
					if t.ID == id {
						p = t
					}
				}
				m.panes = append(m.panes, p)
			}
		}
	}
	if len(m.tabs) == 0 {
		m.addTab(newAgent(filepath.Base(cfg.startDir), cfg.startDir, "", "acceptEdits"))
	}
	// State saved before tabs had colors: give each one its own.
	if len(m.tabs) > 1 {
		same := true
		for _, t := range m.tabs {
			same = same && t.Color == m.tabs[0].Color
		}
		if same {
			for i, t := range m.tabs {
				t.Color = i % len(agentPalette)
			}
		}
	}
	if m.active < 0 || m.active >= len(m.tabs) {
		m.active = 0
	}
	m.normalize()
	m.styleInput()
	return m
}

// addTab appends a tab with the least-used color.
func (m *model) addTab(a *Agent) {
	used := make([]int, len(agentPalette))
	for _, t := range m.tabs {
		used[t.Color%len(agentPalette)]++
	}
	a.Color = 0
	for i := range used {
		if used[i] < used[a.Color] {
			a.Color = i
		}
	}
	m.tabs = append(m.tabs, a)
}

// styleInput paints the input bar and cursor in the active agent's color.
func (m *model) styleInput() {
	a := m.cur()
	c := lipgloss.NewStyle().Foreground(a.color())
	m.input.FocusedStyle.Prompt = c.Bold(true)
	m.input.BlurredStyle.Prompt = c
	m.input.Cursor.Style = c
	m.input.Placeholder = "Message " + a.Name + " · enter to send · ctrl+j for newline · /help"
}

// absorbLimits records new limit readings, crediting the rise to agent a.
func (m *model) absorbLimits(a *Agent, lim map[string]RateWindow) {
	for k, v := range lim {
		prev, seen := m.limits[k]
		delta := 0.0
		switch {
		case !seen:
			// first reading ever: no baseline to measure from
		case prev.ResetsAt != v.ResetsAt:
			delta = v.Utilization // a new window started during the turn
		default:
			delta = v.Utilization - prev.Utilization
		}
		if delta > 0 {
			switch k {
			case "five_hour":
				a.pend5h += delta
			case "seven_day":
				a.pend7d += delta
			}
		}
		m.limits[k] = v
	}
}

func (m *model) cur() *Agent { return m.tabs[m.active] }

func (m *model) Init() tea.Cmd {
	for _, t := range m.tabs {
		if t.isFile() && t.Edit.lsp == nil && m.send != nil {
			m.attachLSP(t)
		}
	}
	cmds := []tea.Cmd{m.input.Focus(), textarea.Blink, tea.SetWindowTitle(appTitle()), inboxTick()}
	if updatesSupported() {
		cmds = append(cmds, checkUpdate(), updateTick())
	}
	return tea.Batch(cmds...)
}

func (m *model) save() {
	s := savedState{Active: m.active, Limits: m.limits, Layout: m.layoutN, Theme: curTheme().name, NoAutoSplit: m.noAutoSplit}
	for _, p := range m.panes {
		id := ""
		if p != nil {
			id = p.ID
		}
		s.Panes = append(s.Panes, id)
	}
	for _, t := range m.tabs {
		s.Tabs = append(s.Tabs, t.toSaved())
	}
	if err := saveState(s); err != nil {
		m.note("could not save state: " + err.Error())
	}
}

func (m *model) shutdown() {
	for _, t := range m.tabs {
		if t.running() {
			t.kill()
		}
	}
	m.save()
	for _, c := range m.lsps {
		c.close()
	}
	unlockProfile()
	if m.restoreIcon != nil {
		m.restoreIcon()
		m.restoreIcon = nil
	}
}

func (m *model) note(s string) { m.flash, m.flashStyle, m.flashAt = s, sWarn, time.Now() }

func (m *model) anyRunning() bool {
	for _, t := range m.tabs {
		if t.running() || t.busy != "" {
			return true
		}
	}
	return false
}

func (m *model) tick() tea.Cmd {
	if m.ticking {
		return nil
	}
	m.ticking = true
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{} })
}

// ---- Update -----------------------------------------------------------

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.resize(msg.Width, msg.Height)
		return m, nil

	case tickMsg:
		m.ticking = false
		m.spin++
		if m.anyRunning() || time.Since(m.flashAt) < 4*time.Second {
			return m, m.tick()
		}
		return m, nil

	case agentEventMsg:
		a := msg.agent
		if msg.gen != a.gen {
			return m, nil
		}
		if t := msg.ev.Type; t == "control_request" || t == "control_cancel_request" {
			m.onControl(a, msg.ev)
			return m, m.tick()
		}
		entry, lim := a.apply(msg.ev)
		m.noteEdits(a, msg.ev)
		m.absorbLimits(a, lim)
		if entry != nil {
			m.ledger = append(m.ledger, *entry)
			if err := appendLedger(*entry); err != nil {
				m.note("usage log: " + err.Error())
			}
		}
		if !m.visible(a) {
			a.Unread = true
		}
		var cmd tea.Cmd
		if lim != nil {
			cmd = m.checkLimits() // at 98% of a limit, stop and sleep until it resets
		}
		return m, cmd

	case lspDiagMsg:
		for _, t := range m.tabs {
			if t.isFile() && strings.EqualFold(filepath.Clean(t.Edit.Path), msg.path) {
				t.Edit.diags = msg.diags
			}
		}
		return m, nil

	case lspCompletionMsg:
		for _, t := range m.tabs {
			if e := t.Edit; e != nil && e.comp != nil && e.comp.reqID == msg.id && strings.EqualFold(e.Path, msg.path) {
				e.comp.all = msg.items
				e.filter()
			}
		}
		return m, nil

	case lspStatusMsg:
		return m, nil

	case updateCheckMsg:
		m.onUpdateCheck(msg)
		return m, m.tick()
	case updateTickMsg:
		return m, tea.Batch(checkUpdate(), updateTick())
	case updateDoneMsg:
		m.onUpdateDone(msg)
		return m, m.tick()

	case lspFormatMsg:
		m.onFormatted(msg.path, func(e *Editor) {
			if e.formatReq != msg.id {
				return
			}
			e.formatReq = 0
			if len(msg.edits) == 0 {
				e.message = "already formatted"
				return
			}
			e.ReplaceText(applyEdits(e.Text(), msg.edits), filepath.Base(strings.TrimSuffix(e.lsp.spec.cmd[0], filepath.Ext(e.lsp.spec.cmd[0]))))
		})
		return m, nil

	case formatDoneMsg:
		m.onFormatted(msg.path, func(e *Editor) {
			switch {
			case msg.err != nil:
				e.message = msg.tool + ": " + msg.err.Error()
			case e.ver != msg.ver:
				e.message = "the file changed while formatting: alt+f again"
			default:
				e.ReplaceText(msg.text, msg.tool)
			}
		})
		return m, nil

	case inboxMsg:
		var sent tea.Cmd
		if r, ok := readInbox(); ok {
			sent = m.handleInbox(r)
		}
		m.resize(m.w, m.h) // the Windows console doesn't report every resize
		return m, tea.Batch(inboxTick(), m.wakeDue(), sent)

	case agentDoneMsg:
		a := msg.agent
		if msg.gen != a.gen {
			return m, nil
		}
		a.cmd = nil
		var extra tea.Cmd // the split's follow-up: making worktrees, or merging
		// A turn that failed on the plan's limit sleeps until it resets
		// rather than ending in an error.
		var hitAt time.Time
		hit := false
		switch {
		case a.StopNote == "error":
			for i := len(a.Lines) - 1; i >= 0; i-- {
				if a.Lines[i].Kind == "err" {
					hit, hitAt = limitError(a.Lines[i].Text)
					break
				}
			}
		case msg.err != nil && a.StopNote == "":
			hit, hitAt = limitError(msg.stderr)
		}
		if hit {
			until, why := limitBlock(m.limits, time.Now())
			if hitAt.After(until) {
				until = hitAt
			}
			if until.IsZero() {
				until = time.Now().Add(retryAfter)
			}
			a.StopNote, a.sleepUntil, a.sleepWhy = "sleep", until, orDefault(why, "usage limit reached")
		}
		switch {
		case a.StopNote == "sleep":
			a.Status = stIdle
		case a.StopNote == "interrupted":
			a.Status = stIdle
			a.add(Line{Kind: "info", Text: "interrupted"})
		case msg.err != nil && a.StopNote == "":
			a.Status = stError
			detail := msg.stderr
			if detail == "" {
				detail = msg.err.Error()
			}
			a.add(Line{Kind: "err", Text: "claude exited: " + detail})
		case a.StopNote == "error":
			a.Status = stError
		default:
			a.Status = stIdle
			// The plan is written: from here the task is implemented, in the
			// tab's own permission mode at its effort.
			if a.splitting {
				a.splitting = false
				extra = m.afterSplitTurn(a)
			} else if a.turnPhase == phasePlan && a.Phase == phasePlan {
				a.Phase, a.planReady = phaseBuild, true
				if a.Stage < 2 {
					a.Stage = 2
				}
				if tasks := turnTasks(a); a.offerSplits && tasks != nil {
					tidySplitReply(a)
					a.add(Line{Kind: "info", Text: fmt.Sprintf("plan ready · it has %d parts that can run at the same time · p runs them in parallel workers, enter implements it all here (%s at %s effort)",
						len(tasks), a.turnMode(), a.turnEffort())})
					m.offerSplit(a, tasks, "")
				} else {
					split := ""
					if a.Parent == "" && cachedGitRoot(a.Cwd) != "" {
						split = " · /parallel to run its independent steps side by side"
					}
					a.add(Line{Kind: "info", Text: fmt.Sprintf("plan ready · switched to %s at %s effort · press enter to implement it, or reply to change the plan (/plan to keep planning)%s",
						a.turnMode(), a.turnEffort(), split)})
				}
			}
		}
		a.Activity = ""
		if a.splitting { // the split turn was stopped or failed
			a.splitting, a.planReady = false, a.splitWas
		}
		if !m.visible(a) {
			a.Unread = true
			m.note(fmt.Sprintf("%s finished", a.Name))
		}
		var cmd tea.Cmd
		if a.StopNote == "sleep" {
			// The queue waits too: it runs after the continued turn.
			m.sleep(a, a.sleepUntil, a.sleepWhy, continuePrompt)
			a.sleepUntil, a.sleepWhy = time.Time{}, ""
		} else if len(a.Queue) > 0 && a.StopNote != "interrupted" {
			next := a.Queue[0]
			a.Queue = a.Queue[1:]
			cmd = m.run(a, next, false)
		}
		if a.Parent != "" && a.StopNote != "sleep" {
			extra = m.workerDone(a)
		}
		m.save()
		return m, tea.Batch(cmd, m.tick(), extra)

	case bgDoneMsg:
		cmd := msg.apply()
		m.save()
		return m, tea.Batch(cmd, m.tick())

	case ctrlTapMsg:
		if m.ctrlPending && msg.seq == m.ctrlSeq && m.overlay == ovNone {
			m.ctrlPending = false
			return m, m.openPalette()
		}
		return m, nil

	case tea.MouseMsg:
		m.ctrlPending = false
		// The update button in the header.
		if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft && msg.Y == 0 &&
			m.upd.btnX1 > m.upd.btnX0 && msg.X >= m.upd.btnX0 && msg.X < m.upd.btnX1 {
			return m, m.pressUpdate()
		}
		if m.overlay == ovKeys {
			switch msg.Button {
			case tea.MouseButtonWheelUp:
				m.palSel = max(0, m.palSel-3)
			case tea.MouseButtonWheelDown:
				m.palSel = min(len(m.palItems)-1, m.palSel+3)
			}
			return m, nil
		}
		if m.overlay != ovNone {
			return m, nil
		}
		if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
			if cmd, ok := m.clickZoneAt(msg.X, msg.Y); ok {
				return m, tea.Batch(cmd, m.tick())
			}
		}
		if m.onSelectMouse(msg) {
			return m, m.tick()
		}
		j := m.paneAt(msg.X, msg.Y)
		if j < 0 || m.panes[j] == nil {
			return m, nil
		}
		p := m.panes[j]
		switch {
		case msg.Button == tea.MouseButtonWheelUp && p.isFile():
			p.Edit.Scroll(-3)
		case msg.Button == tea.MouseButtonWheelDown && p.isFile():
			p.Edit.Scroll(3)
		case msg.Button == tea.MouseButtonWheelUp:
			m.scroll(p, -3)
		case msg.Button == tea.MouseButtonWheelDown:
			m.scroll(p, 3)
		case msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress:
			m.focusPane(j)
			if p.isFile() {
				m.clickFile(p, m.paneRects()[j], msg.X, msg.Y)
			}
		}
		return m, nil

	case tea.KeyMsg:
		return m.onKey(msg)
	}

	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m *model) onKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := k.String()
	debugf("key %q type=%d alt=%v paste=%v", s, k.Type, k.Alt, k.Paste)
	// The Windows console reports a lone Ctrl/Shift/Alt press as a NUL rune;
	// letting it through would put invisible characters into messages.
	// A Ctrl tap on its own (Alt is marked separately; Shift isn't reported)
	// opens the Shortcuts modal once it's clear no key is following.
	if k.Type == tea.KeyRunes && strings.Trim(string(k.Runes), "\x00") == "" {
		if k.Alt || m.overlay != ovNone {
			return m, nil
		}
		// A held Ctrl repeats every few dozen milliseconds: presses that close
		// together are a key being held (often after a ctrl+letter), not a tap.
		now := time.Now()
		held := now.Sub(m.ctrlLast) < ctrlRepeatGap || now.Sub(m.comboAt) < time.Second
		m.ctrlLast = now
		if held {
			m.ctrlPending = false
			return m, nil
		}
		m.ctrlPending = true
		m.ctrlSeq++
		seq := m.ctrlSeq
		return m, tea.Tick(ctrlTapWait, func(time.Time) tea.Msg { return ctrlTapMsg{seq} })
	}
	m.ctrlPending = false
	m.sel = nil // typing ends a selection (it was copied when the drag ended)
	if strings.HasPrefix(s, "ctrl+") {
		m.comboAt = time.Now()
	}
	if s != "ctrl+c" {
		m.armQuit = false
	}
	if s != "ctrl+w" {
		m.armKill = false
	}
	if s == "ctrl+c" {
		if m.anyRunning() && !m.armQuit {
			m.armQuit = true
			m.note("agents are still running — ctrl+c again to stop them and quit")
			return m, m.tick()
		}
		if d := m.dirtyFiles(); len(d) > 0 && !m.armQuit {
			m.armQuit = true
			m.note("unsaved: " + strings.Join(d, ", ") + " — ctrl+c again to quit without saving")
			return m, m.tick()
		}
		m.shutdown()
		return m, tea.Quit
	}

	switch m.overlay {
	case ovNew:
		return m.onFormKey(k)
	case ovFiles:
		return m.onFinderKey(k)
	case ovKeys:
		return m.onPaletteKey(k)
	case ovTheme:
		switch s {
		case "esc", "q":
			m.setTheme(m.themeWas)
			m.overlay = ovNone
		case "up", "k":
			m.themeSel = (m.themeSel - 1 + len(syntaxThemes)) % len(syntaxThemes)
			m.setTheme(m.themeSel)
		case "down", "j":
			m.themeSel = (m.themeSel + 1) % len(syntaxThemes)
			m.setTheme(m.themeSel)
		case "enter", "f12":
			m.setTheme(m.themeSel)
			m.overlay = ovNone
			m.note("editor theme: " + curTheme().label)
			m.save()
		}
		return m, nil
	case ovModel:
		switch s {
		case "esc", "q", "ctrl+e", "f5":
			m.overlay = ovNone
		case "up", "k":
			m.modelSel = (m.modelSel - 1 + len(modelChoices)) % len(modelChoices)
		case "down", "j":
			m.modelSel = (m.modelSel + 1) % len(modelChoices)
		case "enter":
			m.setModel(m.cur(), modelChoices[m.modelSel].id)
			m.overlay = ovNone
		}
		return m, nil
	case ovUsage, ovHelp:
		if s == "esc" || s == "q" || s == "ctrl+u" || s == "f2" || s == "f1" || s == "enter" {
			m.overlay = ovNone
		}
		return m, nil
	case ovBoard:
		switch s {
		case "esc", "q", "ctrl+o", "f3":
			m.overlay = ovNone
		case "up", "k":
			m.boardSel = (m.boardSel - 1 + len(m.tabs)) % len(m.tabs)
		case "down", "j":
			m.boardSel = (m.boardSel + 1) % len(m.tabs)
		case "enter":
			m.switchTo(m.boardSel)
			m.overlay = ovNone
		case "s":
			t := m.tabs[m.boardSel]
			t.Stage = (t.Stage + 1) % len(stages)
			m.save()
		}
		return m, nil
	}

	a := m.cur()
	// A permission card takes its keys first; the rest work as usual.
	if len(a.Asks) > 0 && !a.isFile() && m.onAskKey(a, s) {
		return m, m.tick()
	}
	// So do the parallel offer and a merge's pick card.
	if len(a.Asks) == 0 && !a.isFile() {
		if cmd, ok := m.onOfferKey(a, s); ok {
			return m, tea.Batch(cmd, m.tick())
		}
		if cmd, ok := m.onPickKey(a, s); ok {
			return m, tea.Batch(cmd, m.tick())
		}
	}
	// A focused file gets every key except the app-wide ones.
	if a.isFile() && !appKeys[s] {
		return m, m.editorKey(a, k)
	}
	switch s {
	case "ctrl+n":
		return m, m.openForm()
	case "ctrl+f":
		return m, m.openFinder()
	case "ctrl+l":
		if m.layoutN > 1 {
			m.stepPane(1)
		} else {
			m.switchTo((m.active + 1) % len(m.tabs))
		}
		return m, m.tick()
	case "tab":
		if m.layoutN > 1 {
			m.stepPane(1)
		} else {
			m.switchTo((m.active + 1) % len(m.tabs))
		}
		return m, m.tick()
	case "ctrl+w":
		if a.isFile() && a.Edit.dirty && !m.armKill {
			m.armKill = true
			m.note(a.Name + " has unsaved changes — ctrl+s saves, ctrl+w again closes without saving")
			return m, m.tick()
		}
		if a.Split != nil && !m.armKill {
			m.armKill = true
			m.note("this tab has workers out — ctrl+w again to drop them (nothing is merged) and close it")
			return m, m.tick()
		}
		if a.running() && !m.armKill {
			m.armKill = true
			m.note("this agent is running — ctrl+w again to stop it and close the tab")
			return m, m.tick()
		}
		m.closeTab(m.active)
		later := m.later
		m.later = nil
		return m, later
	case "alt+right", "ctrl+right":
		if m.layoutN > 1 {
			m.stepPane(1)
		} else {
			m.switchTo((m.active + 1) % len(m.tabs))
		}
		return m, m.tick()
	case "alt+left", "ctrl+left":
		if m.layoutN > 1 {
			m.stepPane(-1)
		} else {
			m.switchTo((m.active - 1 + len(m.tabs)) % len(m.tabs))
		}
		return m, m.tick()
	// Modified arrow keys never reach the app in the Windows console, so the
	// ctrl+letter and F-key bindings are the ones the hints advertise.
	case "ctrl+t", "f8", "alt+down", "ctrl+pgdown":
		m.cycleTab(1)
		return m, m.tick()
	case "ctrl+r", "f7", "alt+up", "ctrl+pgup":
		m.cycleTab(-1)
		return m, m.tick()
	case "ctrl+g", "f4":
		m.setLayout(m.layoutN%maxPanes + 1)
		m.note(fmt.Sprintf("%d pane(s) · ctrl+g changes · tab moves between panes · ctrl+t shows another tab in a pane", m.layoutN))
		return m, m.tick()
	case "f12":
		m.overlay, m.themeSel, m.themeWas = ovTheme, activeTheme, activeTheme
		return m, nil
	case "ctrl+e", "f5":
		m.overlay, m.modelSel = ovModel, 0
		for i, c := range modelChoices {
			if c.id == a.Model {
				m.modelSel = i
			}
		}
		return m, nil
	case "shift+tab", "f6":
		m.cycleMode(a)
		return m, m.tick()
	case "alt+m":
		m.cycleModel(a)
		return m, m.tick()
	case "alt+e":
		m.setEffort(a, "")
		return m, m.tick()
	case "alt+1", "alt+2", "alt+3", "alt+4", "alt+5", "alt+6", "alt+7", "alt+8", "alt+9":
		if n := int(s[4] - '1'); n < len(m.tabs) {
			m.switchTo(n)
		}
		return m, m.tick()
	case "ctrl+u", "f2":
		m.ledger = loadLedger() // pick up turns other windows logged
		m.overlay = ovUsage
		return m, nil
	case "ctrl+o", "f3":
		m.overlay, m.boardSel = ovBoard, m.active
		return m, nil
	case "f1":
		return m, m.openPalette()
	case "ctrl+s":
		a.Stage = (a.Stage + 1) % len(stages)
		m.save()
		return m, nil
	case "ctrl+p":
		m.sidebar = !m.sidebar
		m.layout()
		return m, nil
	case "esc":
		if a.sleeping() {
			m.cancelSleep(a)
			return m, nil
		}
		if a.running() {
			a.StopNote = "interrupted"
			a.Queue = nil
			a.kill()
			m.note("interrupting " + a.Name)
			return m, m.tick()
		}
		return m, nil
	case "pgup":
		m.scroll(a, -(m.paneH(a) - 2))
		return m, nil
	case "pgdown":
		m.scroll(a, m.paneH(a)-2)
		return m, nil
	case "ctrl+end", "ctrl+b":
		a.follow = true
		return m, nil
	case "enter":
		text := strings.TrimSpace(m.input.Value())
		if text == "" && a.planReady && !a.running() {
			text = implementPrompt // enter on its own after a plan: go ahead
		}
		if text == "" && a.reviewReady && !a.running() {
			text = fmt.Sprintf(reviewPrompt, a.reviewNote) // after a merge: check it
		}
		if text == "" {
			return m, nil
		}
		m.input.Reset()
		if strings.HasPrefix(text, "/") && m.command(text) {
			later := m.later
			m.later = nil
			return m, tea.Batch(m.tick(), later)
		}
		return m, m.submit(a, text)
	}

	var cmd tea.Cmd
	m.input, cmd = m.input.Update(k)
	return m, cmd
}

// submit sends text now, or queues it behind the running turn.
func (m *model) submit(a *Agent, text string) tea.Cmd {
	if a.sleeping() {
		a.Queue = append(a.Queue, text)
		a.add(Line{Kind: "you", Text: text + "  (queued until the limit resets)"})
		return nil
	}
	if a.running() {
		a.Queue = append(a.Queue, text)
		a.add(Line{Kind: "you", Text: text + "  (queued)"})
		return nil
	}
	// Several things at once while implementing: see whether they could
	// run in parallel before starting (offer.go).
	if a.Phase == phaseBuild && !a.planReady && looksMultiStep(text) && m.canOffer(a) {
		return m.checkSplit(a, text)
	}
	return m.run(a, text, true)
}

// run starts a turn, unless the plan's limits are nearly spent: then the
// tab sleeps until they reset and sends text then.
func (m *model) run(a *Agent, text string, echo bool) tea.Cmd {
	if until, why := limitBlock(m.limits, time.Now()); !until.IsZero() {
		if echo {
			a.add(Line{Kind: "you", Text: text})
		}
		m.sleep(a, until, why, text)
		return nil
	}
	return m.runNow(a, text, echo)
}

// runNow starts a turn whatever the limits say.
func (m *model) runNow(a *Agent, text string, echo bool) tea.Cmd {
	if echo {
		a.add(Line{Kind: "you", Text: text})
	}
	a.planReady, a.reviewReady = false, false
	a.offer, a.offerText = nil, ""
	if a.Phase == "" {
		a.Phase = phasePlan
	}
	if a.Stage == 0 {
		a.Stage = 1 // Backlog -> Planning on the first message
	}
	a.follow = true
	// Planning turns mark parts that could run in parallel (offer.go).
	a.offerSplits = a.turnMode() == "plan" && !a.splitting && m.canOffer(a)
	if err := startTurn(a, text, m.cfg.planPrompt, m.send); err != nil {
		a.Status = stError
		a.add(Line{Kind: "err", Text: "could not start claude: " + err.Error()})
	}
	m.save()
	return m.tick()
}

// command handles local /commands. It returns false to pass the text to claude.
func (m *model) command(text string) bool {
	a := m.cur()
	name, arg, _ := strings.Cut(text, " ")
	arg = strings.TrimSpace(arg)
	switch name {
	case "/help", "/keys", "/shortcuts":
		m.openPalette()
	case "/name", "/rename":
		if arg != "" {
			a.Name = arg
			m.styleInput()
		}
	case "/cd":
		if a.running() {
			m.note("wait for the turn to finish (or esc) before changing directory")
			return true
		}
		dir, err := resolveDir(arg, a.Cwd)
		if err != nil {
			m.note(err.Error())
			return true
		}
		if dir != a.Cwd {
			a.Cwd, a.SessionID, a.Context = dir, "", 0
			a.Phase, a.planReady = phasePlan, false
			a.add(Line{Kind: "info", Text: "directory → " + dir + " (new session)"})
		}
	case "/model":
		if arg == "" {
			m.overlay = ovModel
			return true
		}
		m.setModel(a, strings.TrimPrefix(arg, "default"))
	case "/effort":
		m.setEffort(a, arg)
		return true
	case "/mode":
		if !contains(permModes, arg) {
			m.note("modes: " + strings.Join(permModes, ", "))
			return true
		}
		a.Mode = arg
		a.add(Line{Kind: "info", Text: "permission mode → " + arg})
	case "/stage":
		for i, st := range stages {
			if strings.EqualFold(st, arg) || arg == strconv.Itoa(i+1) {
				a.Stage = i
				m.save()
				return true
			}
		}
		m.note("stages: " + strings.Join(stages, ", "))
	case "/new", "/reset":
		if a.running() {
			m.note("wait for the turn to finish (or esc) first")
			return true
		}
		a.SessionID, a.Plan, a.Context = "", nil, 0
		a.Phase, a.planReady = phasePlan, false
		a.add(Line{Kind: "info", Text: "── new session · planning first ──"})
	case "/clear":
		a.Lines = nil
		a.dirty = true
	case "/parallel", "/workers":
		m.splitCmd(a, arg)
	case "/merge":
		m.later = m.mergeCmd(a)
	case "/plan":
		if arg == "clear" {
			a.Plan = nil
			break
		}
		// Back to planning: plan mode until the next plan is written.
		a.Phase, a.planReady = phasePlan, false
		a.add(Line{Kind: "info", Text: "planning · plan mode at " + a.turnEffort() + " effort until the plan is written"})
	case "/theme", "/themes":
		if arg == "" {
			m.overlay, m.themeSel, m.themeWas = ovTheme, activeTheme, activeTheme
			return true
		}
		i := themeIndex(arg)
		if i < 0 {
			var names []string
			for _, t := range syntaxThemes {
				names = append(names, t.name)
			}
			m.note("themes: " + strings.Join(names, ", "))
			return true
		}
		m.setTheme(i)
		m.note("editor theme: " + curTheme().label)
	case "/split", "/layout", "/panes":
		n, err := strconv.Atoi(arg)
		if err != nil || n < 1 || n > maxPanes {
			m.note("usage: /split 1, 2, 3 or 4")
			return true
		}
		m.setLayout(n)
	case "/open", "/edit", "/code":
		if arg == "" {
			m.openFinder()
			return true
		}
		p := arg
		if !filepath.IsAbs(p) {
			p = filepath.Join(a.Cwd, p)
		}
		if err := m.openFile(p, a.Cwd); err != nil {
			m.note(err.Error())
		}
		return true
	case "/wake":
		if !a.sleeping() {
			m.note(a.Name + " isn't sleeping")
			return true
		}
		m.wake(a, true) // starts the turn; the caller keeps the screen ticking
	case "/update":
		m.later = m.pressUpdate()
		return true
	case "/usage":
		m.overlay = ovUsage
	case "/board":
		m.overlay, m.boardSel = ovBoard, m.active
	case "/quit", "/exit":
		m.shutdown()
		os.Exit(0)
	default:
		return false
	}
	m.save()
	return true
}

// resize lays the screen out for the visible window. On Windows the resize
// event carries the console's buffer size (often thousands of lines tall),
// so the window itself is measured instead.
func (m *model) resize(w, h int) {
	if tw, th, err := term.GetSize(os.Stdout.Fd()); err == nil && tw > 0 && th > 0 {
		w, h = tw, th
	}
	if w <= 0 || h <= 0 || h > 1000 || w > 2000 {
		return
	}
	if w == m.w && h == m.h {
		return
	}
	m.w, m.h = w, h
	m.layout()
}

// appKeys keep their app-wide meaning even while a file has focus.
var appKeys = map[string]bool{
	"ctrl+n": true, "ctrl+w": true, "ctrl+g": true, "f4": true, "ctrl+t": true, "f8": true, "ctrl+r": true, "f7": true,
	"ctrl+u": true, "f2": true, "ctrl+o": true, "f3": true, "f1": true, "ctrl+p": true, "ctrl+f": true, "ctrl+l": true,
	"f5": true, "f12": true, "alt+1": true, "alt+2": true, "alt+3": true, "alt+4": true, "alt+5": true, "alt+6": true, "alt+7": true,
	"alt+8": true, "alt+9": true, "alt+left": true, "alt+right": true, "alt+up": true, "alt+down": true,
	"ctrl+pgup": true, "ctrl+pgdown": true, "ctrl+left": true, "ctrl+right": true,
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func resolveDir(p, base string) (string, error) {
	if p == "" {
		return "", fmt.Errorf("usage: /cd <directory>")
	}
	if strings.HasPrefix(p, "~") {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, p[1:])
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	p = filepath.Clean(p)
	st, err := os.Stat(p)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("not a directory: %s", p)
	}
	return p, nil
}

func (m *model) switchTo(i int) {
	if i == m.active || i < 0 || i >= len(m.tabs) {
		return
	}
	m.show(i)
	a := m.cur()
	m.flash, m.flashStyle, m.flashAt = fmt.Sprintf("%s %d %s  %s", gActive, i+1, a.Name, a.Cwd), lipgloss.NewStyle().Foreground(a.color()).Bold(true), time.Now()
}

func (m *model) closeTab(i int) {
	t := m.tabs[i]
	if t.running() {
		t.StopNote = "interrupted"
		t.kill()
	}
	if t.Split != nil {
		m.later = m.cancelSplit(t)
	}
	p, w := m.workerParent(t)
	m.tabs = append(m.tabs[:i], m.tabs[i+1:]...)
	if w != nil && !w.Done {
		// Its changes so far are still merged with the others'.
		w.Done = true
		p.add(Line{Kind: "info", Text: w.label() + " · closed"})
		if p.Split.pending() == 0 {
			m.later = m.mergeSplit(p)
		}
	}
	if len(m.tabs) == 0 {
		m.addTab(newAgent(filepath.Base(m.cfg.startDir), m.cfg.startDir, "", "acceptEdits"))
	}
	if m.active >= len(m.tabs) {
		m.active = len(m.tabs) - 1
	}
	m.normalize()
	m.styleInput()
	m.note("closed " + t.Name + " (its Claude session can still be resumed with claude --resume " + t.SessionID + ")")
	m.save()
}

// ---- new tab form --------------------------------------------------------

const (
	fName = iota
	fDir
	fModel
	fTask
	fMode // not a text input: cycled with ←/→
)

func (m *model) openForm() tea.Cmd {
	mk := func(ph string) textinput.Model {
		t := textinput.New()
		t.Placeholder = ph
		t.Prompt = ""
		t.CharLimit = 0
		t.Width = 50
		return t
	}
	a := m.cur()
	m.form = []textinput.Model{mk("agent name (defaults to folder)"), mk("working directory"), mk("blank = default · opus · sonnet · haiku"), mk("optional — first message to send")}
	m.form[fDir].SetValue(a.Cwd)
	m.formMode = 1 // acceptEdits
	m.formFoc, m.formErr = 0, ""
	m.overlay = ovNew
	return m.form[0].Focus()
}

func (m *model) onFormKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.overlay = ovNone
		return m, nil
	case "tab", "down":
		return m, m.formFocus((m.formFoc + 1) % 5)
	case "shift+tab", "up":
		return m, m.formFocus((m.formFoc + 4) % 5)
	case "left", "right":
		if m.formFoc == fMode {
			d := 1
			if k.String() == "left" {
				d = len(permModes) - 1
			}
			m.formMode = (m.formMode + d) % len(permModes)
			return m, nil
		}
	case "enter":
		return m, m.createFromForm()
	}
	if m.formFoc == fMode {
		return m, nil
	}
	var cmd tea.Cmd
	m.form[m.formFoc], cmd = m.form[m.formFoc].Update(k)
	return m, cmd
}

func (m *model) formFocus(i int) tea.Cmd {
	for j := range m.form {
		m.form[j].Blur()
	}
	m.formFoc = i
	if i < len(m.form) {
		return m.form[i].Focus()
	}
	return nil
}

func (m *model) createFromForm() tea.Cmd {
	dir, err := resolveDir(strings.TrimSpace(m.form[fDir].Value()), m.cfg.startDir)
	if err != nil {
		m.formErr = err.Error()
		return nil
	}
	name := strings.TrimSpace(m.form[fName].Value())
	if name == "" {
		name = filepath.Base(dir)
	}
	a := newAgent(name, dir, strings.TrimSpace(m.form[fModel].Value()), permModes[m.formMode])
	m.addTab(a)
	// Fill an empty pane if there is one, otherwise replace the focused one.
	for j, p := range m.panes {
		if p == nil {
			m.focus = j
			break
		}
	}
	m.panes[m.focus] = a
	m.active = len(m.tabs) - 1
	m.normalize()
	m.overlay = ovNone
	m.styleInput()
	task := strings.TrimSpace(m.form[fTask].Value())
	if task != "" {
		return m.run(a, task, true)
	}
	m.save()
	return nil
}
