package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/Joibel/ghsa-manager/internal/model"
	"github.com/Joibel/ghsa-manager/internal/queue"
	"github.com/Joibel/ghsa-manager/internal/render"
	"github.com/Joibel/ghsa-manager/internal/state"
)

type styles struct {
	header, heading, accent, dim, warn, bad, good lipgloss.Style
}

func newStyles() styles {
	return styles{
		header:  lipgloss.NewStyle().Faint(true),
		heading: lipgloss.NewStyle().Bold(true),
		accent:  lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true),
		dim:     lipgloss.NewStyle().Faint(true),
		warn:    lipgloss.NewStyle().Foreground(lipgloss.Color("3")),
		bad:     lipgloss.NewStyle().Foreground(lipgloss.Color("1")),
		good:    lipgloss.NewStyle().Foreground(lipgloss.Color("2")),
	}
}

func statusStyle(st styles, s model.Status) lipgloss.Style {
	switch s {
	case model.Ready:
		return st.good
	case model.NoFork, model.NoPublicPR:
		return st.bad
	case model.NeedsCI, model.NeedsReview, model.ChecklistOpen, model.MovePublic:
		return st.warn
	case model.ForkNoPRs:
		return st.dim
	}
	return st.dim
}

// View draws the screen, on the terminal's alternate screen.
func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.WindowTitle = "ghsa-manager"
	return v
}

// render is the header, then layout A or an advisory's checklist screen, then
// the footer.
func (m Model) render() string {
	st := newStyles()
	s := m.loadState()
	queueIDs := make([]string, 0, len(s.Queue))
	for _, e := range s.Queue {
		queueIDs = append(queueIDs, e.GHSA)
	}
	lists := render.Checklists(m.snap, s.Checks, m.deps.Supported)
	head := []string{m.header(st, s), ""}
	if a, ok := m.advisory(m.listID); ok {
		top, body, first, last := m.checklistView(st, a, lists[a.ID], s.Checks[a.ID])
		body = m.highlight(body, 0, len(body), first, last)
		return m.frame(st, append(head, top, ""), body, first, last, m.footer(st, s))
	}
	rows := m.rows(s)
	// The column heading stays put, unless the set's sections bring their own.
	if !slices.ContainsFunc(rows, func(r row) bool { return r.kind == rowColumns }) {
		head = append(head, st.header.Render(render.ColumnHeader(false)))
	}
	cursor := m.cursor(rows)
	body := make([]string, 0, len(rows))
	for _, r := range rows {
		body = append(body, m.rowText(st, r, s, queueIDs, lists[r.adv.ID]))
	}
	if len(rows) > 0 && rows[cursor].selectable() {
		lo, hi := sectionSpan(rows, cursor)
		body = m.highlight(body, lo, hi, cursor, cursor)
	}
	return m.frame(st, head, body, cursor, cursor, m.footer(st, s))
}

// header is the screen's top line: the upstream repository on the left, and
// the CI queue and fetch on the right.
func (m Model) header(st styles, s *state.State) string {
	name := m.deps.Repo
	if name == "" {
		name = "ghsa-manager"
	}
	left := " " + st.accent.Render(name)
	queued := 0
	for _, e := range s.Queue {
		queued += len(e.Pending)
	}
	right := fmt.Sprintf("running %d/%d", queue.InFlight(s, m.mirrorInFlight, m.countedAt), m.maxRuns)
	if m.maxRuns == 0 {
		right += " (paused)"
	}
	right += fmt.Sprintf(" · queued %d", queued)
	if m.rehearsing {
		right += " · rehearsing…"
	}
	if !m.snap.FetchedAt.IsZero() {
		right += " · fetched " + m.snap.FetchedAt.Format("15:04")
	}
	gap := 2
	if m.width > 0 {
		gap = max(m.width-lipgloss.Width(left)-lipgloss.Width(right)-1, 2)
	}
	return left + strings.Repeat(" ", gap) + right
}

// frame joins a screen's fixed head lines, its body and its footer. When they
// don't all fit the terminal, it shows only the part of the body around lines
// first to last (the selection), so the head and footer stay on screen.
func (m Model) frame(st styles, head, body []string, first, last int, footer string) string {
	foot := append([]string{""}, strings.Split(footer, "\n")...)
	if m.height > 0 {
		body = scroll(st, body, first, last, max(1, m.height-len(head)-len(foot)))
	}
	return strings.Join(slices.Concat(head, body, foot), "\n")
}

// scroll fits lines into height, keeping first to last in view. A marker line
// at either end counts the lines hidden beyond it; below three lines there's
// no room for markers.
func scroll(st styles, lines []string, first, last, height int) []string {
	if len(lines) <= height {
		return lines
	}
	if height < 3 {
		start := window(len(lines), first, last, height)
		return lines[start : start+height]
	}
	// Leave a line for each marker, then give back the one an end in view
	// doesn't need.
	start := window(len(lines), first, last, height-2)
	end := start + height - 2
	switch {
	case start == 0:
		end++
	case end == len(lines):
		start--
	}
	out := make([]string, 0, height)
	if start > 0 {
		out = append(out, st.dim.Render(fmt.Sprintf(" ↑ %d more", start)))
	}
	out = append(out, lines[start:end]...)
	if end < len(lines) {
		out = append(out, st.dim.Render(fmt.Sprintf(" ↓ %d more", len(lines)-end)))
	}
	return out
}

// window is where a view of height lines starts in n lines (n > height) so it
// holds first to last, centred where there's room. If first to last is taller
// than height, it starts at first.
func window(n, first, last, height int) int {
	start := first - max(0, height-(last-first+1))/2
	return max(0, min(n-height, start))
}

func (m Model) rowText(st styles, r row, s *state.State, queueIDs []string, cl model.Checklist) string {
	switch r.kind {
	case rowHeading:
		return st.heading.Render(" " + r.text)
	case rowColumns:
		return st.header.Render(r.text)
	case rowConflict: // under the set entry's MERGE cell
		indent := strings.Index(render.ColumnHeader(true), "MERGE")
		text := r.text
		if m.width > 0 {
			text = render.Truncate(text, m.width-indent)
		}
		return st.dim.Render(strings.Repeat(" ", indent) + text)
	case rowPR:
		p := r.adv.PRs[r.pr]
		p.StartError = s.Failures[r.adv.ID][p.Number]
		return render.PRLine(p, m.deps.Now(), r.pos > 0, prMark(st, s, r.adv.ID, p.Number))
	case rowAdvisory:
		return m.advisoryText(st, r, s, queueIDs, cl)
	}
	return ""
}

// advisoryText is an advisory's row: its cells, the set's when it's in the
// set, and its title.
func (m Model) advisoryText(st styles, r row, s *state.State, queueIDs []string, cl model.Checklist) string {
	a := r.adv
	fork := render.ForkText(a)
	if a.MainNotGreen() && cherryPicksBusy(a, s) {
		fork += "  " + st.warn.Render("⚠ main not green")
	}
	relStyle := st.warn
	if cl.Complete() {
		relStyle = st.good
	}
	var set *render.SetCells
	if r.pos > 0 {
		set = &render.SetCells{Pos: r.pos, Merge: render.MergeText(s.Rehearsal, a.ID)}
	}
	line := render.AdvisoryLine(render.QueueLabel(a.ID, queueIDs), a.ID,
		statusStyle(st, a.StatusWith(cl)).Render(fmt.Sprintf("%-14s", render.StatusText(a, cl))),
		relStyle.Render(fmt.Sprintf("%-4s", render.CountText(cl))), fork, set)
	return line + m.title(a, lipgloss.Width(line))
}

// title is the advisory's title, after two spaces, trimmed to the terminal
// width left after the rest of the line (used columns wide).
func (m Model) title(a model.Advisory, used int) string {
	if a.Summary == "" {
		return ""
	}
	room := render.DefaultTitleWidth
	if m.width > 0 {
		room = m.width - used - 2
	}
	if room < 4 {
		return ""
	}
	return "  " + render.Truncate(a.Summary, room)
}

// prMark is a PR row's note under the STATE column: "queued for CI" while
// it waits in the queue, "CI started" while the tool waits on a run it started
// for it. It comes padded to the column's width, or empty.
func prMark(st styles, s *state.State, ghsa string, pr int) string {
	cell := func(style lipgloss.Style, text string) string {
		return style.Render(fmt.Sprintf("%-*s", render.StateWidth, text))
	}
	switch {
	case queue.QueuedPR(s, ghsa, pr):
		return cell(st.warn, "queued for CI")
	case slices.ContainsFunc(s.InFlight, func(f state.Flight) bool { return f.GHSA == ghsa && f.PR == pr }):
		return cell(st.accent, "CI started")
	}
	return ""
}

// cherryPicksBusy reports whether any non-main PR of the advisory is queued or
// in flight.
func cherryPicksBusy(a model.Advisory, s *state.State) bool {
	base := map[int]string{}
	for _, p := range a.PRs {
		base[p.Number] = p.Base
	}
	for _, e := range s.Queue {
		if e.GHSA != a.ID {
			continue
		}
		for _, n := range e.Pending {
			if base[n] != "main" {
				return true
			}
		}
	}
	for _, f := range s.InFlight {
		if f.GHSA == a.ID && base[f.PR] != "main" {
			return true
		}
	}
	return false
}

// footer is the push box while a start runs, the status line, any error,
// then a y/n prompt or the help.
func (m Model) footer(st styles, s *state.State) string {
	var lines []string
	if m.running != "" {
		lines = append(lines, m.pushBox(st)...)
	}
	if m.status != "" {
		lines = append(lines, wrapHelp(m.status, m.width)...)
	}
	if m.err != "" {
		lines = append(lines, st.bad.Render(" error: "+m.err))
	}
	var help []string
	switch {
	case m.confirmFork != "":
		lines = append(lines, " make a fork for "+m.confirmFork+"? y/n")
	case m.confirmCVE:
		if at := s.Checks[m.listID].CVERequested; !at.IsZero() {
			lines = append(lines, " a CVE was already requested for "+m.listID+" on "+render.Day(at)+"; request again? y/n")
		} else {
			lines = append(lines, " request a CVE for "+m.listID+"? y/n")
		}
	case m.listID != "":
		help = []string{checklistHelp, checklistScreenHelp}
	default:
		help = m.help()
	}
	for _, h := range help {
		for _, l := range wrapHelp(h, m.width) {
			lines = append(lines, st.dim.Render(l))
		}
	}
	return strings.Join(lines, "\n")
}

// pushBox is the box shown while a start runs: ghsa-ci.sh pushes over SSH,
// which waits for a YubiKey touch that's easy to miss. It counts the time so
// far, and offers esc to cancel on the main screen, where esc isn't "back".
func (m Model) pushBox(st styles) []string {
	waited := m.deps.Now().Sub(m.runningSince).Truncate(time.Second)
	body := []string{
		st.heading.Render("Starting CI for " + m.running + "…"),
		"If your YubiKey is blinking, touch it.",
		st.dim.Render(fmt.Sprintf("%s so far · gives up after %s", clock(waited), clock(runTimeout))),
	}
	if m.listID == "" {
		body = append(body, st.dim.Render("esc cancel"))
	}
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("6")).
		Padding(0, 2).MarginLeft(1)
	return strings.Split(box.Render(strings.Join(body, "\n")), "\n")
}

// clock is a duration as m:ss.
func clock(d time.Duration) string {
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

// wrapHelp lays a help text out as footer lines no wider than width, breaking
// it only between keys, at its " · " separators. An unknown width (0) keeps it
// on one line; a key wider than the line gets a line of its own.
func wrapHelp(text string, width int) []string {
	if width <= 0 {
		return []string{" " + text}
	}
	var lines []string
	line := ""
	for _, k := range strings.Split(text, " · ") {
		switch {
		case line == "":
			line = " " + k
		case lipgloss.Width(line+" · "+k) <= width:
			line += " · " + k
		default:
			lines = append(lines, line)
			line = " " + k
		}
	}
	return append(lines, line)
}
