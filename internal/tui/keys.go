package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/Joibel/ghsa-manager/internal/model"
	"github.com/Joibel/ghsa-manager/internal/queue"
	"github.com/Joibel/ghsa-manager/internal/releaseset"
	"github.com/Joibel/ghsa-manager/internal/state"
)

// The keys follow todaydeck's: the arrow keys move, letters are for actions,
// enter opens the work (the advisory's Claude session), b opens the selection
// in the browser and p picks it for the release set.

// Help for the main screen: the selected row's keys, then the keys for the
// whole screen.
const (
	advisoryHelp = "enter Claude · b open advisory · c mark/unmark for CI · t/B send to top/bottom of queue · x clear stuck runs · R report CI now · l checklist · p add to/remove from set · K/J move in set"
	prHelp       = "enter Claude · b open PR · c run CI on this PR, even if green, or unmark it · t/B send to top/bottom of queue · x clear stuck runs · R report CI now · l checklist · p add to/remove from set · K/J move in set"
	forkHelp     = " · f make fork"
	// publicHelp and publicPRHelp are advisoryHelp and prHelp for an advisory
	// fixed in public, whose CI runs upstream on every push.
	publicHelp   = "enter Claude · b open advisory · l checklist · p add to/remove from set · K/J move in set"
	publicPRHelp = "enter Claude · b open PR · l checklist · p add to/remove from set · K/J move in set"
	screenHelp   = "↑↓ move · +/- more/fewer runs at once · S sort set · M rehearse merge · A Claude on set · r refresh · q quit"
	// sectionsHelp replaces screenHelp's first key when there's more than one
	// section to tab between.
	sectionsHelp = "tab/↑↓ move"
)

// help is the main screen's help: the selected row's keys (f only where
// there's no fork yet), then the screen's.
func (m Model) help() []string {
	screen := screenHelp
	if len(sectionStarts(m.rows(m.loadState()))) > 1 {
		screen = sectionsHelp + strings.TrimPrefix(screen, "↑↓ move")
	}
	sel, ok := m.selected()
	if !ok {
		return []string{screen}
	}
	rowHelp := advisoryHelp
	switch {
	case sel.adv.FixedInPublic() && sel.kind == rowPR:
		rowHelp = publicPRHelp
	case sel.adv.FixedInPublic():
		rowHelp = publicHelp
	case sel.kind == rowPR:
		rowHelp = prHelp
	}
	if sel.adv.Fork == "" && !sel.adv.Public() {
		rowHelp += forkHelp
	}
	return []string{rowHelp, screen}
}

func (m Model) key(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch {
	case m.confirmFork != "":
		return m.confirm(msg)
	case m.confirmCVE:
		return m.confirmCVERequest(msg)
	case m.listID != "":
		return m.listKey(msg)
	}
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case keyUp, keyDown, keyTab, keyShiftTab:
		m.navKey(msg.String())
	case keyEsc:
		m.cancelStart()
	case "r":
		return m, m.fetch()
	case "+", "=":
		m.maxRuns++
		// Starts wait for a fresh in-flight count.
		return m, m.fetch()
	case "-":
		m.maxRuns = max(0, m.maxRuns-1)
	case "S":
		m.updateState(func(s *state.State) error {
			s.Sort = string(releaseset.NextSort(releaseset.Sort(s.Sort)))
			return nil
		})
	case "M":
		return m.rehearseSet()
	case "A":
		return m.openReleaseSession()
	default:
		if sel, ok := m.selected(); ok {
			return m.action(msg.String(), sel)
		}
	}
	return m, nil
}

// navKey moves the cursor: up and down a row, tab and shift+tab a section.
func (m *Model) navKey(k string) {
	switch k {
	case keyUp:
		m.moveCursor(-1)
	case keyDown:
		m.moveCursor(1)
	case keyTab:
		m.tab(1)
	case keyShiftTab:
		m.tab(-1)
	}
}

// cancelStart cancels the CI start under way, if there is one.
func (m *Model) cancelStart() {
	if m.cancelRun != nil {
		m.cancelRun()
		m.note("stopping the start for " + m.running + "…")
	}
}

// action applies a key to the selected row's advisory or PR.
func (m Model) action(k string, sel row) (Model, tea.Cmd) {
	if sel.adv.FixedInPublic() && slices.Contains([]string{"c", "t", "B", "R", "x"}, k) {
		m.note(sel.adv.ID + " is fixed in public: its CI runs upstream on every push")
		return m, nil
	}
	switch k {
	case "c":
		if sel.kind == rowPR {
			return m.togglePRMark(sel)
		}
		return m.toggleMark(sel)
	case "t":
		m.updateState(func(s *state.State) error { queue.ToTop(s, sel.adv.ID); return nil })
	case "B":
		m.updateState(func(s *state.State) error { queue.ToBottom(s, sel.adv.ID); return nil })
	case "R":
		return m.reportNow(sel)
	case "x":
		m.updateState(func(s *state.State) error { queue.ClearFlights(s, sel.adv.ID); return nil })
		m.note(sel.adv.ID + ": forgot its in-flight runs")
	case keyEnter:
		return m, m.openSession(sel.adv)
	case "b":
		if sel.kind == rowPR {
			m.open(sel.adv.PRs[sel.pr].URL)
		} else {
			m.open(sel.adv.URL)
		}
	case "f":
		m.forkKey(sel.adv)
	case "l":
		m.listID, m.listCursor = sel.adv.ID, 0
	case "p", "J", "K":
		m.setKey(k, sel.adv.ID)
	}
	return m, nil
}

// forkKey asks before making a fork for an advisory without one. A low
// advisory never gets one: its fix is public.
func (m *Model) forkKey(a model.Advisory) {
	switch {
	case a.Public():
		m.note(a.ID + " is low severity: its fix goes in a public PR, not a fork")
	case a.Fork == "":
		m.confirmFork = a.ID
	}
}

// setKey adds the advisory to the release set or removes it (p), or moves it
// down (J) or up (K) one place in the set.
func (m *Model) setKey(k, id string) {
	if k == "p" {
		m.updateState(func(s *state.State) error { releaseset.Toggle(s, id); return nil })
		return
	}
	delta := 1
	if k == "K" {
		delta = -1
	}
	var moved bool
	if m.updateState(func(s *state.State) error { moved = releaseset.Move(s, id, delta); return nil }) && !moved {
		m.note(id + " is not in the release set")
	}
}

// openSession opens a's Claude session, off the Bubble Tea loop: the tmux
// calls can block briefly. The session's prompt names the checklist's open and
// stale items.
func (m Model) openSession(a model.Advisory) tea.Cmd {
	var open []model.Item
	for _, r := range m.checklist(a).Results {
		if r.State == model.ItemOpen || r.State == model.ItemStale {
			open = append(open, r.Item)
		}
	}
	openSession := m.deps.OpenSession
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		note, err := openSession(ctx, a, open)
		if err != nil {
			return noteMsg(fmt.Sprintf("couldn't open a Claude session for %s: %v", a.ID, err))
		}
		return noteMsg(note)
	}
}

// openReleaseSession opens the release set's Claude session, off the Bubble Tea
// loop, given the set's advisories in order. With an empty set, it notes so
// and opens nothing.
func (m Model) openReleaseSession() (Model, tea.Cmd) {
	set := m.releaseSet()
	if len(set) == 0 {
		return m, nil
	}
	openRelease := m.deps.OpenReleaseSession
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		note, err := openRelease(ctx, set)
		if err != nil {
			return noteMsg("couldn't open a Claude session for the release set: " + err.Error())
		}
		return noteMsg(note)
	}
}

// releaseSet is the release set's advisories in order, as the last snapshot
// has them. When there are none, it notes why: no snapshot yet, or an empty set.
func (m *Model) releaseSet() []model.Advisory {
	if m.snap.FetchedAt.IsZero() {
		m.note("no snapshot yet; wait for the first fetch")
		return nil
	}
	s := m.loadState()
	set := releaseset.Arrange(m.snap.Advisories, s.Set, releaseset.Sort(s.Sort)).Set
	if len(set) == 0 {
		m.note("the release set is empty")
	}
	return set
}

// toggleMark takes the advisory's PRs that haven't started off the queue, if
// it has any; otherwise it queues its non-green PRs for CI, adding them to
// its entry if it's waiting on runs it started.
func (m Model) toggleMark(sel row) (Model, tea.Cmd) {
	var marked, unmarked bool
	if !m.updateState(func(s *state.State) error {
		if queue.Waiting(s, sel.adv.ID) {
			queue.Unqueue(s, sel.adv.ID)
			unmarked = true
			return nil
		}
		marked = queue.Mark(s, sel.adv)
		return nil
	}) {
		return m, nil
	}
	switch {
	case unmarked:
		m.note(sel.adv.ID + ": unmarked; runs already started carry on")
		return m, nil
	case !marked:
		m.note(sel.adv.ID + ": nothing to run (every PR is green on its head, or already running)")
		return m, nil
	}
	// Starts wait for a fresh in-flight count.
	return m, m.fetch()
}

// togglePRMark queues the selected PR for CI, whatever its CI shows, or takes
// it off the queue if it's waiting there.
func (m Model) togglePRMark(sel row) (Model, tea.Cmd) {
	ghsa, p := sel.adv.ID, sel.adv.PRs[sel.pr]
	n := p.Number
	var got queue.PRMark
	var unmarked bool
	if !m.updateState(func(s *state.State) error {
		if queue.QueuedPR(s, ghsa, n) {
			queue.UnmarkPR(s, ghsa, n)
			unmarked = true
			return nil
		}
		got = queue.MarkPR(s, ghsa, p)
		return nil
	}) {
		return m, nil
	}
	pr := fmt.Sprintf("%s #%d", ghsa, n)
	switch {
	case unmarked:
		m.note(pr + ": unmarked")
	case got == queue.PRRunning:
		m.note(pr + ": the run it started hasn't finished (x forgets it, if it's stuck)")
	default:
		m.note(pr + ": queued for CI")
		// Starts wait for a fresh in-flight count.
		return m, m.fetch()
	}
	return m, nil
}

// reportNow posts the advisory's current CI results without running anything,
// for CI started outside the tool. It needs at least one PR with a run.
func (m Model) reportNow(sel row) (Model, tea.Cmd) {
	if !slices.ContainsFunc(sel.adv.PRs, func(p model.FixPR) bool { return p.CI.State != model.CINever }) {
		m.note(sel.adv.ID + ": no CI has run yet, so nothing to report")
		return m, nil
	}
	m.note(sel.adv.ID + ": reporting CI on the advisory")
	return m, m.report(sel.adv.ID, false)
}

func (m *Model) open(url string) {
	if url == "" {
		return
	}
	if err := m.deps.Open(url); err != nil {
		m.note("couldn't open " + url + ": " + err.Error())
	}
}

func (m Model) confirm(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	id := m.confirmFork
	m.confirmFork = ""
	if msg.String() != "y" {
		return m, nil
	}
	makeFork := m.deps.MakeFork
	return m, func() tea.Msg {
		if err := makeFork(context.Background(), id); err != nil {
			return noteMsg(fmt.Sprintf("couldn't make a fork for %s: %v", id, err))
		}
		return noteMsg("made a fork for " + id + "; refresh with r")
	}
}
