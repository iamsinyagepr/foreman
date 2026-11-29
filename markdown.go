package main

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	mdBold     = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	mdCode     = regexp.MustCompile("`([^`]+)`")
	mdHeading  = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
	mdBullet   = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)$`)
	mdNumbered = regexp.MustCompile(`^(\s*)(\d+)[.)]\s+(.*)$`)
	mdCheck    = regexp.MustCompile(`^(\s*)[-*]\s+\[([ xX~>\-])\]\s+(.*)$`)
)

// inlineMD highlights **bold** and `code` spans within one line. Bold is
// split out first so **`code`** comes out as bold code.
func inlineMD(s string, base lipgloss.Style) string {
	var out strings.Builder
	last := 0
	for _, loc := range mdBold.FindAllStringSubmatchIndex(s, -1) {
		out.WriteString(codeMD(s[last:loc[0]], base, sCode))
		out.WriteString(codeMD(s[loc[2]:loc[3]], sStrong, sCode.Bold(true)))
		last = loc[1]
	}
	out.WriteString(codeMD(s[last:], base, sCode))
	return out.String()
}

func codeMD(s string, base, code lipgloss.Style) string {
	var out strings.Builder
	last := 0
	for _, loc := range mdCode.FindAllStringSubmatchIndex(s, -1) {
		out.WriteString(base.Render(s[last:loc[0]]))
		out.WriteString(code.Render(s[loc[2]:loc[3]]))
		last = loc[1]
	}
	out.WriteString(base.Render(s[last:]))
	return out.String()
}

// renderMarkdown turns an assistant message into styled, wrapped lines of at
// most w cells. It covers what agents actually write: headings, lists,
// checklists, bold, inline code and fenced code blocks.
func renderMarkdown(text string, w int) []string {
	var out []string
	inFence := false
	wrapTo := func(s string, indent int) {
		for i, ln := range wrap(s, w-indent) {
			pad := strings.Repeat(" ", indent)
			if i == 0 {
				pad = ""
			}
			out = append(out, pad+ln)
		}
	}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, " \t")
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			lang := strings.TrimPrefix(strings.TrimSpace(line), "```")
			if inFence && lang != "" {
				out = append(out, sDim.Render("  "+lang))
			}
			continue
		}
		if inFence {
			out = append(out, sCodeBlock.Render(" "+ansi.Truncate(strings.ReplaceAll(line, "\t", "    "), w-2, "…")))
			continue
		}
		if m := mdCheck.FindStringSubmatch(line); m != nil {
			icon := sDim.Render("○ ")
			st := sText
			switch m[2] {
			case "x", "X":
				icon, st = sGood.Render("√ "), sDim
			case "~", ">", "-":
				icon, st = sWarn.Render("► "), sStrong
			}
			wrapTo(m[1]+icon+inlineMD(m[3], st), len(m[1])+2)
			continue
		}
		if m := mdHeading.FindStringSubmatch(line); m != nil {
			wrapTo(sHeading.Render(m[2]), 0)
			continue
		}
		if m := mdBullet.FindStringSubmatch(line); m != nil {
			wrapTo(m[1]+sBullet.Render("• ")+inlineMD(m[2], sText), len(m[1])+2)
			continue
		}
		if m := mdNumbered.FindStringSubmatch(line); m != nil {
			n := m[2] + ". "
			wrapTo(m[1]+sBullet.Render(n)+inlineMD(m[3], sText), len(m[1])+len(n))
			continue
		}
		if line == "" {
			out = append(out, "")
			continue
		}
		wrapTo(inlineMD(line, sText), 0)
	}
	return out
}
