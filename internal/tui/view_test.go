package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/stretchr/testify/assert"
)

func TestView_LayoutA(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 1}
	m := load(t, newModel(t, f), f)
	m = key(m, "c") // queue GHSA-aaaa; one slot of three is taken in the mirror
	v := m.View()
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
	v := m.View()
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
	rows := m.rows()
	full := strings.Count(m.View(), "\n") + 1
	height := full - 2 // two rows don't fit
	next, _ := m.Update(tea.WindowSizeMsg{Width: 200, Height: height})
	m = asModel(t, next)

	v := m.View()
	assert.Equal(t, height, strings.Count(v, "\n")+1, "the screen is exactly the terminal's height")
	assert.Contains(t, v, "AUTHOR", "the header stays")
	assert.Contains(t, v, "running 3/3", "the footer stays")

	for range rows {
		m = key(m, "down")
	}
	v = m.View()
	assert.Equal(t, height, strings.Count(v, "\n")+1)
	assert.Contains(t, v, "AUTHOR")
	assert.Contains(t, v, rows[len(rows)-1].adv.ID, "the selected last row is in view")
	assert.NotContains(t, v, rows[0].adv.ID, "the top rows have scrolled off")
}

func TestWindow(t *testing.T) {
	lines := strings.Split("0 1 2 3 4 5 6 7 8 9", " ")
	assert.Equal(t, lines, window(lines, 9, 9, 10), "everything fits")
	assert.Equal(t, []string{"0", "1", "2"}, window(lines, 0, 0, 3), "the top")
	assert.Equal(t, []string{"4", "5", "6"}, window(lines, 5, 5, 3), "centred")
	assert.Equal(t, []string{"7", "8", "9"}, window(lines, 9, 9, 3), "the bottom")
	assert.Equal(t, []string{"4", "5", "6"}, window(lines, 4, 6, 3), "a block that just fits")
	assert.Equal(t, []string{"4", "5"}, window(lines, 4, 8, 2), "a block too tall starts at its top")
}
