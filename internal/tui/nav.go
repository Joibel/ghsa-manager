package tui

import "slices"

// The named keys, as Bubble Tea spells them.
const (
	keyUp       = "up"
	keyDown     = "down"
	keyEnter    = "enter"
	keyEsc      = "esc"
	keyTab      = "tab"
	keyShiftTab = "shift+tab"
)

// Moving around, as in todaydeck: the arrow keys move row by row, running on
// from one section into the next; tab and shift+tab jump to the next or
// previous section's first advisory, wrapping. A section runs from a heading
// (the release set, the other drafts, a contributor) to the next. Letters are
// for actions only.

// sectionStarts are the first selectable rows of the sections, in order. A
// section with none (the other drafts' heading, when contributor headings
// follow it) is skipped. Without headings, the whole list is one section.
func sectionStarts(rows []row) []int {
	var out []int
	fresh := true
	for i, r := range rows {
		switch {
		case r.kind == rowHeading:
			fresh = true
		case fresh && r.selectable():
			out = append(out, i)
			fresh = false
		}
	}
	return out
}

// sectionSpan is the section holding row i: from its heading, or the top, to
// the next heading, or the end.
func sectionSpan(rows []row, i int) (int, int) {
	hi := len(rows)
	for j := i + 1; j < len(rows); j++ {
		if rows[j].kind == rowHeading {
			hi = j
			break
		}
	}
	for j := i; j >= 0; j-- {
		if rows[j].kind == rowHeading {
			return j, hi
		}
	}
	return 0, hi
}

// tab moves the cursor to the next (dir 1) or previous (-1) section's first
// advisory, wrapping. With one section, it stays put.
func (m *Model) tab(dir int) {
	rows := m.rows(m.loadState())
	starts := sectionStarts(rows)
	if len(starts) < 2 {
		return
	}
	cur := m.cursor(rows)
	// The cursor's section is the last that starts at or before it.
	k := len(starts) - 1
	if next := slices.IndexFunc(starts, func(s int) bool { return s > cur }); next >= 0 {
		k = max(0, next-1)
	}
	r := rows[starts[(k+dir+len(starts))%len(starts)]]
	m.selID, m.selPR = r.adv.ID, r.pr
}
