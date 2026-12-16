package tui

import (
	"image/color"
	"regexp"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Adapted from todaydeck's highlight.go. Where the cursor is shows as two
// backgrounds: a faint tint over the selected section, and a stronger one
// across the cursor's lines. Both are shades of the terminal's own background,
// which it reports at start (until then, or if it never does, a dark one is
// assumed), so they suit its theme.

// shades are the two backgrounds, as SGR sequences.
type shades struct{ section, cursor string }

func (m Model) shades() shades {
	bg := m.bg
	if bg == nil {
		bg = color.Black
	}
	shade := func(by float64) string {
		c := lipgloss.Lighten(bg, by)
		if m.lightBg {
			c = lipgloss.Darken(bg, by*0.7)
		}
		return ansi.NewStyle().BackgroundColor(c).String()
	}
	return shades{section: shade(0.06), cursor: shade(0.16)}
}

// resets end every styled run; the background goes back on after each.
var resets = regexp.MustCompile(`\x1b\[0?m`)

// tint gives line the background bg across w columns, keeping its own
// styling.
func tint(line string, w int, bg string) string {
	line += strings.Repeat(" ", max(w-lipgloss.Width(line), 0))
	return bg + resets.ReplaceAllLiteralString(line, "\x1b[m"+bg) + "\x1b[m"
}

// highlight tints lines lo to hi-1 (the selected section) faintly, and first
// to last (the cursor's) more strongly, across the terminal's width.
func (m Model) highlight(lines []string, lo, hi, first, last int) []string {
	sh := m.shades()
	out := make([]string, len(lines))
	for i, l := range lines {
		switch {
		case i >= first && i <= last:
			out[i] = tint(l, m.width, sh.cursor)
		case i >= lo && i < hi:
			out[i] = tint(l, m.width, sh.section)
		default:
			out[i] = l
		}
	}
	return out
}
