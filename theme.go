package main

import "github.com/charmbracelet/lipgloss"

// The only place colors and glyphs are defined. Color values mirror
// upskaleapp/src/styles/tokens.css.
var (
	cAccent   = lipgloss.Color("#00d2a6") // --color-accent
	cClaude   = lipgloss.Color("#d97757") // --color-claude
	cOffset   = lipgloss.Color("#ffd84d") // --color-offset
	cDanger   = lipgloss.Color("#e5484d") // --color-danger
	cSteel    = lipgloss.Color("#5c6068") // --color-steel
	cHairline = lipgloss.Color("#22262f") // --color-hairline-dark
	cSurface  = lipgloss.Color("#171a21") // --color-studio-preview-dark-surface
	cInk      = lipgloss.Color("#0f1115") // --color-slate
	cText     = lipgloss.Color("#cbd2d9") // --color-hairline (body text; bold text is --color-on-ink)
	cBlue     = lipgloss.Color("#2f6fed") // --color-chart-blue
	cViolet   = lipgloss.Color("#8b5cf6") // --color-chart-violet
	cGreen    = lipgloss.Color("#25d366") // --color-whatsapp
	cAmber    = lipgloss.Color("#e8a33d") // --color-chart-amber
	cWhite    = lipgloss.Color("#ffffff") // --color-on-ink
)

// Each agent tab gets one of these, so the active agent is recognisable at a
// glance: its tab, its card borders, the input box and the cursor all use it.
var agentPalette = []lipgloss.Color{cAccent, cClaude, cBlue, cOffset, cViolet, cGreen, cAmber}

// Glyphs are limited to what the Windows console's default font (Consolas)
// can draw; anything else shows up as a box and can shift the layout.
const (
	gLogo    = "♦"
	gActive  = "►"
	gYou     = "»"
	gAI      = "●"
	gTool    = "►"
	gResult  = "└"
	gDone    = "√"
	gFail    = "×"
	gIdle    = "○"
	gSleep   = "z"
	gUnread  = "●"
	gPending = "○"
	gCurrent = "►"
	gAsk     = "?"
)

var spinner = []string{"|", "/", "-", "\\"}

var (
	sDim       = lipgloss.NewStyle().Foreground(cSteel)
	sText      = lipgloss.NewStyle().Foreground(cText)
	sStrong    = lipgloss.NewStyle().Foreground(cWhite).Bold(true)
	sAccent    = lipgloss.NewStyle().Foreground(cAccent)
	sGood      = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sClaude    = lipgloss.NewStyle().Foreground(cClaude)
	sWarn      = lipgloss.NewStyle().Foreground(cOffset)
	sErr       = lipgloss.NewStyle().Foreground(cDanger)
	sBold      = lipgloss.NewStyle().Bold(true)
	sLabel     = lipgloss.NewStyle().Foreground(cSteel).Bold(true)
	sTool      = lipgloss.NewStyle().Foreground(cBlue).Bold(true)
	sSub       = lipgloss.NewStyle().Foreground(cViolet)
	sHeading   = lipgloss.NewStyle().Foreground(cAccent).Bold(true).Underline(true)
	sBullet    = lipgloss.NewStyle().Foreground(cClaude).Bold(true)
	sCode      = lipgloss.NewStyle().Foreground(cOffset).Background(cHairline)
	sCodeBlock = lipgloss.NewStyle().Foreground(cText).Background(cSurface)
	sYouMsg    = lipgloss.NewStyle().Foreground(cWhite).Background(cHairline).Bold(true)
	sTabOn     = lipgloss.NewStyle().Foreground(cInk).Bold(true).Padding(0, 1)
	sTabOff    = lipgloss.NewStyle().Background(cHairline).Padding(0, 1)
	sTabNew    = lipgloss.NewStyle().Foreground(cSteel).Padding(0, 1)
	sRule      = lipgloss.NewStyle().Foreground(cHairline)
	sSelRow    = lipgloss.NewStyle().Foreground(cInk).Bold(true)
	sKey       = lipgloss.NewStyle().Foreground(cText).Background(cHairline).Padding(0, 1)
)
