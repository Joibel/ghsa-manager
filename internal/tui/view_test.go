package tui

import (
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Joibel/ghsa-manager/internal/model"
	"github.com/Joibel/ghsa-manager/internal/state"
)

func TestView_LayoutA(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 1}
	m := load(t, newModel(t, f), f)
	m = key(m, "c") // queue GHSA-aaaa; one slot of three is taken in the mirror
	v := screen(m)
	for _, want := range []string{
		"GHSA-aaaa-bbbb-cccc",
		"needs CI",
		"⚠ main not green",
		"release-4.1  #2",
		"✓ green 2h ago",
		"alice approved (stale)",
		"GHSA-gggg-hhhh-iiii",
		"no fork",
		"running 1/3",
		"#1   mallory-fixer",
		"AUTHOR",
		"REL",
		"0/6",
	} {
		assert.Contains(t, v, want)
	}
}

func TestView_AdvisoryTitles(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m = asModel(t, next)
	v := screen(m)
	assert.Contains(t, v, "Workflow archive lookup crosses namespaces")
	for _, line := range strings.Split(v, "\n") {
		if strings.Contains(line, "GHSA-gggg-hhhh-iiii") {
			assert.LessOrEqual(t, lipgloss.Width(line), 100, "a long title is trimmed to the terminal width")
			assert.Contains(t, line, "…")
		}
	}
}

func TestView_ScrollsToFitTheTerminal(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	rows := m.rows(m.loadState())
	full := strings.Count(screen(m), "\n") + 1
	height := full - 2 // two rows don't fit
	// Wide enough for each help line to stay on one line.
	next, _ := m.Update(tea.WindowSizeMsg{Width: lipgloss.Width(" " + advisoryHelp + forkHelp), Height: height})
	m = asModel(t, next)

	v := screen(m)
	assert.Equal(t, height, strings.Count(v, "\n")+1, "the screen is exactly the terminal's height")
	assert.Contains(t, v, "AUTHOR", "the header stays")
	assert.Contains(t, v, "running 3/3", "the footer stays")
	assert.Contains(t, v, "↓ 3 more")
	assert.NotRegexp(t, `↑ \d+ more`, v)

	for range rows {
		m = key(m, "down")
	}
	v = screen(m)
	assert.Equal(t, height, strings.Count(v, "\n")+1)
	assert.Contains(t, v, "AUTHOR")
	assert.Contains(t, v, rows[len(rows)-1].adv.ID, "the selected last row is in view")
	assert.NotContains(t, v, rows[0].adv.ID, "the top rows have scrolled off")
	assert.Contains(t, v, "↑ 3 more")
	assert.NotRegexp(t, `↓ \d+ more`, v)
}

func TestView_HelpWrapsToTheTerminal(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	full := strings.Count(screen(m), "\n") + 1
	height := full - 2
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: height})
	m = asModel(t, next)

	v := screen(m)
	assert.Equal(t, height, strings.Count(v, "\n")+1, "the wrapped help counts towards the terminal's height")
	foot := strings.Split(ansi.Strip(m.footer(newStyles(), m.loadState())), "\n")
	require.Greater(t, len(foot), 2, "the help takes more than one line")
	for _, line := range foot {
		assert.LessOrEqual(t, lipgloss.Width(line), 100, line)
	}
	assert.True(t, strings.HasSuffix(v, foot[len(foot)-1]), "the footer ends the screen")
	for _, k := range strings.Split(strings.Join(m.help(), " · "), " · ") {
		assert.True(t, slices.ContainsFunc(foot, func(l string) bool { return strings.Contains(l, k) }), "%q is on one footer line", k)
		assert.Contains(t, v, k)
	}
}

func TestWrapHelp(t *testing.T) {
	assert.Equal(t, []string{" a b · c d · e"}, wrapHelp("a b · c d · e", 0), "unknown width: one line")
	assert.Equal(t, []string{" a b · c d · e"}, wrapHelp("a b · c d · e", 14))
	assert.Equal(t, []string{" a b · c d", " e"}, wrapHelp("a b · c d · e", 13))
	assert.Equal(t, []string{" a b", " c d", " e"}, wrapHelp("a b · c d · e", 5))
	assert.Equal(t, []string{" a b", " c d", " e"}, wrapHelp("a b · c d · e", 2), "a key too wide for the line still shows")
}

func TestScroll(t *testing.T) {
	lines := strings.Split("0 1 2 3 4 5 6 7 8 9", " ")
	st := newStyles()
	sc := func(first, last, height int) string {
		return strings.Join(scroll(st, lines, first, last, height), "|")
	}
	assert.Equal(t, "0|1|2|3|4|5|6|7|8|9", sc(9, 9, 10), "everything fits")
	assert.Equal(t, "0|1|2|3|"+st.dim.Render(" ↓ 6 more"), sc(0, 0, 5), "the top")
	assert.Equal(t, st.dim.Render(" ↑ 4 more")+"|4|5|6|"+st.dim.Render(" ↓ 3 more"), sc(5, 5, 5), "the middle")
	assert.Equal(t, st.dim.Render(" ↑ 6 more")+"|6|7|8|9", sc(9, 9, 5), "the bottom")
	assert.Equal(t, st.dim.Render(" ↑ 4 more")+"|4|5|6|"+st.dim.Render(" ↓ 3 more"), sc(4, 6, 5), "a block that just fits")
	assert.Equal(t, "4|5", sc(4, 8, 2), "too short for markers; a block too tall starts at its top")
}

// Review Focus #4: with an empty set the screen is what it was before the
// release set existed. These lines were captured from the commit before it;
// since then the help lines have changed, to name the set's keys and follow
// the selection, and the counts have moved from the footer to a header.
func TestEmptySetLooksLikeToday(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	lines := strings.Split(screen(m), "\n")
	want := []string{
		" ghsa-manager  running 3/3 · queued 0 · fetched 14:00",
		"",
		" Q  GHSA                 STATE          REL  BRANCH       PR   AUTHOR          CI                             REVIEWS",
		" ·  GHSA-aaaa-bbbb-cccc  needs CI       0/6  fork ✓  Workflow archive lookup crosses namespaces",
		"                                             main         #1   mallory-fixer   ✗ red 1h ago                   ",
		"                                             release-4.1  #2                   ✓ green 2h ago                 alice approved (stale)",
		"                                             release-4.0  #3                   never                          ",
		" ·  GHSA-dddd-eeee-ffff  needs CI       0/6  fork ✓",
		"                                             main         #1                   ✗ red 1h ago                   ",
		" ·  GHSA-gggg-hhhh-iiii  no fork        0/6    very long title very long title very long title very long t…",
		"",
	}
	require.Len(t, lines, len(want)+2)
	assert.Equal(t, want, lines[:len(want)])
	assert.Equal(t, []string{" " + advisoryHelp, " " + screenHelp}, lines[len(want):])
	assert.NotContains(t, screen(m), "RELEASE SET")
	assert.NotContains(t, screen(m), "OTHER DRAFTS")
}

// The set's rows carry their position and MERGE cell, as status prints them.
func TestView_SetRows(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := newModel(t, f)
	require.NoError(t, state.Update(m.deps.StatePath, func(s *state.State) error {
		s.Set = []string{idD, idA}
		s.Rehearsal = &model.Rehearsal{At: now(), Order: []string{idD, idA}, Results: map[string]string{idD: "clean", idA: "collides with 1"}}
		return nil
	}))
	m = load(t, m, f)
	lines := strings.Split(screen(m), "\n")[2:] // below the header
	want := []string{
		" RELEASE SET · 2 picked · rehearsal 14:00 (out of date)",
		" #  Q  GHSA                 STATE          REL  MERGE                       BRANCH       PR   AUTHOR          CI                             REVIEWS",
		" 1  ·  GHSA-dddd-eeee-ffff  needs CI       0/6  clean                       fork ✓",
		"                                                                            main         #1                   ✗ red 1h ago                   ",
		" 2  ·  GHSA-aaaa-bbbb-cccc  needs CI       0/6  collides with 1             fork ✓  Workflow archive lookup crosses namespaces",
		"                                                                            main         #1   mallory-fixer   ✗ red 1h ago                   ",
		"                                                                            release-4.1  #2                   ✓ green 2h ago                 alice approved (stale)",
		"                                                                            release-4.0  #3                   never                          ",
		" OTHER DRAFTS · 1",
		" Q  GHSA                 STATE          REL  BRANCH       PR   AUTHOR          CI                             REVIEWS",
		" ·  GHSA-gggg-hhhh-iiii  no fork        0/6    very long title very long title very long title very long t…",
	}
	require.Greater(t, len(lines), len(want))
	assert.Equal(t, want, lines[:len(want)])
}

// lineAfter is the view line that follows the one containing s.
func lineAfter(t *testing.T, v, s string) string {
	t.Helper()
	lines := strings.Split(v, "\n")
	i := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, s) })
	require.GreaterOrEqual(t, i, 0, "no line contains %q", s)
	require.Less(t, i+1, len(lines))
	return lines[i+1]
}

func TestMergeColumn(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3, rehearseRep: setReport()}
	m := newModel(t, f)
	setState(t, m, []string{idD, idA}, "")
	m = load(t, m, f)
	m = runRehearsal(t, m)

	v := screen(m)
	assert.Contains(t, v, " 1  ·  GHSA-dddd-eeee-ffff  needs CI       0/6  clean ")
	assert.Contains(t, v, " 2  ·  GHSA-aaaa-bbbb-cccc  needs CI       0/6  collides with 1 ")
	merge := strings.Repeat(" ", 48) // under the MERGE cell
	assert.Equal(t, merge+"main: a.go, b.go", lineAfter(t, v, idA),
		"one line per failing branch, between the advisory and its PRs")
	assert.Equal(t, merge+"release-4.1: c.go", lineAfter(t, v, "main: a.go, b.go"))
	assert.Contains(t, lineAfter(t, v, "release-4.1: c.go"), "main         #1   mallory-fixer")
	assert.Contains(t, lineAfter(t, v, idD), "main         #1", "a clean entry has no conflict lines")

	var conflicts []row
	for _, r := range m.rows(stateOf(t, m)) {
		if r.kind == rowConflict {
			conflicts = append(conflicts, r)
		}
	}
	require.Len(t, conflicts, 2)
	for _, r := range conflicts {
		assert.False(t, r.selectable())
	}
	m.selID, m.selPR = idA, -1
	m = key(m, "down")
	assert.Equal(t, 0, selectedRow(t, m).pr, "the cursor steps over the conflict lines")

	next, _ := m.Update(tea.WindowSizeMsg{Width: 60, Height: 100})
	m = asModel(t, next)
	assert.Equal(t, merge+"main: a.go,…", lineAfter(t, screen(m), idA), "trimmed to the terminal width")

	// A record written since (by the CLI) has the words but not the paths.
	require.NoError(t, state.Update(m.deps.StatePath, func(s *state.State) error {
		s.Rehearsal.At = s.Rehearsal.At.Add(time.Minute)
		return nil
	}))
	v = screen(m)
	assert.Contains(t, v, "collides with 1")
	assert.NotContains(t, v, "a.go")
	assert.NotContains(t, v, "c.go")
}

func TestSetHeaderFreshnessSkipsPublished(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3, rehearseRep: setReport()}
	m := load(t, newModel(t, f), f)
	// Published since the last fetch pruned the set: the rehearsal skips it.
	setState(t, m, []string{"GHSA-zzzz-zzzz-zzzz", idD, idA}, "")
	m = runRehearsal(t, m)
	assert.Contains(t, screen(m), "RELEASE SET · 2 picked · rehearsal 14:00 (current)\n")
}

func TestSetHeaderOlderRun(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := newModel(t, f)
	require.NoError(t, state.Update(m.deps.StatePath, func(s *state.State) error {
		s.Set = []string{idD}
		s.Rehearsal = &model.Rehearsal{At: now().Add(-48 * time.Hour), Order: []string{idD}}
		return nil
	}))
	m = load(t, m, f)
	assert.Contains(t, screen(m), "RELEASE SET · 1 picked · rehearsal 24 Nov 14:00 (out of date)\n")
}

func TestSetHeaderFreshness(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3, rehearseRep: setReport()}
	f.snap.UpstreamTips = map[string]string{"main": "m1", "release-4.1": "r1"}
	m := newModel(t, f)
	setState(t, m, []string{idD, idA}, "")
	m = load(t, m, f)
	m = runRehearsal(t, m)
	assert.Contains(t, screen(m), "RELEASE SET · 2 picked · rehearsal 14:00 (current)\n")

	f.snap = snapshot()
	f.snap.UpstreamTips = map[string]string{"main": "m1", "release-4.1": "r1"}
	f.snap.Advisories[0].PRs[1].HeadSHA = old // idA's release-4.1 PR got a new head
	m = load(t, m, f)
	assert.Contains(t, screen(m), "RELEASE SET · 2 picked · rehearsal 14:00 (out of date)\n")

	f.snap = snapshot()
	f.snap.UpstreamTips = map[string]string{"main": "m2", "release-4.1": "r1"}
	m = load(t, m, f)
	assert.Contains(t, screen(m), "RELEASE SET · 2 picked · rehearsal 14:00 (current) · upstream moved\n")
}

func TestView_AltScreenAndTitle(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	v := load(t, newModel(t, f), f).View()
	assert.True(t, v.AltScreen)
	assert.Equal(t, "ghsa-manager", v.WindowTitle)
}

// The header names the upstream on the left and puts the counts against the
// right edge.
func TestHeader(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := newModel(t, f)
	m.deps.Repo = "owner/repo"
	m = load(t, m, f)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 40})
	m = asModel(t, next)
	head := strings.Split(screen(m), "\n")[0]
	assert.True(t, strings.HasPrefix(head, " owner/repo  "), head)
	assert.True(t, strings.HasSuffix(head, "running 3/3 · queued 0 · fetched 14:00"), head)
	assert.Equal(t, 79, lipgloss.Width(head))

	m = key(key(key(m, "-"), "-"), "-")
	assert.Contains(t, strings.Split(screen(m), "\n")[0], "running 3/0 (paused)")
}

// The status line shows the last thing that happened, not a stack of them.
func TestStatusLineIsTheLatest(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	next, _ := m.Update(noteMsg("first"))
	next, _ = asModel(t, next).Update(noteMsg("second"))
	v := screen(asModel(t, next))
	assert.NotContains(t, v, "first")
	assert.Contains(t, v, " second")
}

// The cursor's row has the strong tint, and the rest of its section the faint
// one; other sections have none.
func TestView_TintsTheCursorAndItsSection(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := newModel(t, f)
	setState(t, m, []string{idD}, "")
	m = load(t, m, f)
	sh := m.shades()
	lines := strings.Split(m.render(), "\n")
	tinted := func(s string) string {
		for _, l := range lines {
			if strings.Contains(ansi.Strip(l), s) {
				return l
			}
		}
		t.Fatalf("no line contains %q", s)
		return ""
	}
	assert.True(t, strings.HasPrefix(tinted(idD), sh.cursor), "the cursor's row")
	assert.True(t, strings.HasPrefix(tinted("RELEASE SET"), sh.section), "its section's heading")
	assert.False(t, strings.HasPrefix(tinted(idA), sh.section), "another section")
	assert.False(t, strings.HasPrefix(tinted("OTHER DRAFTS"), sh.section))

	next, _ := m.Update(tea.BackgroundColorMsg{Color: color.White})
	light := asModel(t, next)
	assert.True(t, light.lightBg)
	assert.NotEqual(t, sh, light.shades(), "the shades follow the terminal's background")
}
