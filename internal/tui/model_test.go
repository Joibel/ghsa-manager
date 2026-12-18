package tui

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Joibel/ghsa-manager/internal/model"
	"github.com/Joibel/ghsa-manager/internal/rehearse"
	"github.com/Joibel/ghsa-manager/internal/runner"
	"github.com/Joibel/ghsa-manager/internal/source"
	"github.com/Joibel/ghsa-manager/internal/state"
)

const (
	h1  = "1111111111111111111111111111111111111111"
	old = "0000000000000000000000000000000000000000"
	idA = "GHSA-aaaa-bbbb-cccc"
	idD = "GHSA-dddd-eeee-ffff"

	cvssA = "CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:U/C:H/I:N/A:N"
)

func now() time.Time { return time.Date(2026, 11, 26, 14, 0, 0, 0, time.UTC) }

func snapshot() source.Snapshot {
	green := model.CI{State: model.CIGreen, RunHeadSHA: h1, FinishedAt: now().Add(-2 * time.Hour)}
	red := model.CI{State: model.CIRed, RunHeadSHA: h1, FinishedAt: now().Add(-time.Hour)}
	return source.Snapshot{FetchedAt: now(), Advisories: []model.Advisory{
		{ID: idA, Fork: "o/a", URL: "https://adv/a", Summary: "Workflow archive lookup crosses namespaces",
			Description: "Any user can read another namespace's archived workflows.",
			CVSSVector:  cvssA, CVSSScore: 6.5,
			Vulns: []model.Vulnerability{
				{Package: "github.com/argoproj/argo-workflows/v4", Range: ">= 4.0.0, < 4.0.7", Patched: "4.0.7"},
				{Package: "github.com/argoproj/argo-workflows/v4", Range: ">= 4.1.0, < 4.1.3", Patched: "4.1.3"},
			},
			Credits: []model.Credit{{User: "eve-finder", Type: "finder", State: "accepted"}},
			PRs: []model.FixPR{
				{Number: 1, Base: "main", HeadSHA: h1, CI: red, URL: "https://pr/a1", Author: "mallory-fixer"},
				{Number: 2, Base: "release-4.1", HeadSHA: h1, CI: green, URL: "https://pr/a2",
					Reviews: []model.Review{{User: "alice", State: "APPROVED", CommitID: old}}},
				{Number: 3, Base: "release-4.0", HeadSHA: h1, URL: "https://pr/a3"},
			}},
		{ID: idD, Fork: "o/d", URL: "https://adv/d", PRs: []model.FixPR{
			{Number: 1, Base: "main", HeadSHA: h1, CI: red},
		}},
		{ID: "GHSA-gggg-hhhh-iiii", URL: "https://adv/g", Summary: strings.Repeat("very long title ", 20)},
	}, Releases: []model.ReleaseBranch{
		// release-4.2 has only an RC, so it's always expected.
		{Name: "release-4.2", Major: 4, Minor: 2},
		{Name: "release-4.1", Major: 4, Minor: 1, GA: true},
		{Name: "release-4.0", Major: 4, Minor: 0, GA: true},
	}}
}

type fakes struct {
	rehearseErr error
	// rehearseRep is what Rehearse returns, with rehearseErr; rehearsals are
	// the set IDs each call was given.
	rehearseRep rehearse.Report
	rehearsals  [][]string
	statePath   string
	runErr      error
	cveErr      error
	sessionErr  error
	snap        source.Snapshot
	runs        [][]int
	runResult   []runner.Result
	opened      []string
	forks       []string
	reported    []string
	reruns      []int64
	cves        []string
	sessions    []session
	// releaseSessions are the set IDs each OpenReleaseSession call was given.
	releaseSessions [][]string
	inFlight        int
	lockedInRep     bool
}

// session is one OpenSession call.
type session struct {
	id   string
	open []model.Item
}

func newModel(t *testing.T, f *fakes) Model {
	t.Helper()
	f.statePath = filepath.Join(t.TempDir(), "state.json")
	return New(Deps{
		Fetch:    func(context.Context, map[string]model.RecordedBase) source.Snapshot { return f.snap },
		InFlight: func(context.Context) (int, error) { return f.inFlight, nil },
		Run: func(_ context.Context, _ string, prs []int) ([]runner.Result, error) {
			f.runs = append(f.runs, prs)
			return f.runResult, f.runErr
		},
		Report: func(_ context.Context, _ *state.State, a model.Advisory) error {
			f.reported = append(f.reported, a.ID)
			// Review #11: the state lock must be free while the network call runs.
			done := make(chan struct{})
			go func() {
				_ = state.Update(f.statePath, func(*state.State) error { return nil })
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				f.lockedInRep = true
			}
			return nil
		},
		Rerun:    func(_ context.Context, runID int64) error { f.reruns = append(f.reruns, runID); return nil },
		MakeFork: func(_ context.Context, id string) error { f.forks = append(f.forks, id); return nil },
		Open:     func(url string) error { f.opened = append(f.opened, url); return nil },
		RequestCVE: func(_ context.Context, ghsa string) error {
			f.cves = append(f.cves, ghsa)
			return f.cveErr
		},
		OpenSession: func(_ context.Context, a model.Advisory, open []model.Item) (string, error) {
			f.sessions = append(f.sessions, session{id: a.ID, open: open})
			if f.sessionErr != nil {
				return "", f.sessionErr
			}
			return "Started Claude on " + a.ID, nil
		},
		OpenReleaseSession: func(_ context.Context, set []model.Advisory) (string, error) {
			f.releaseSessions = append(f.releaseSessions, ids(set))
			return "Started Claude on release-set", nil
		},
		Rehearse: func(_ context.Context, set []model.Advisory) (rehearse.Report, error) {
			f.rehearsals = append(f.rehearsals, ids(set))
			return f.rehearseRep, f.rehearseErr
		},
		StatePath: f.statePath,
		MaxRuns:   3,
		Supported: 2,
		Now:       now,
	})
}

// ids are the advisories' GHSA IDs, in order.
func ids(advs []model.Advisory) []string {
	out := make([]string, 0, len(advs))
	for _, a := range advs {
		out = append(out, a.ID)
	}
	return out
}

// load delivers a fetch result to the model, as Init's command would.
func load(t *testing.T, m Model, f *fakes) Model {
	t.Helper()
	m, _ = loadCmd(t, m, f)
	return m
}

// loadCmd delivers a fresh fetch result and returns the command it produced.
func loadCmd(t *testing.T, m Model, f *fakes) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(snapMsg{snap: f.snap, inFlight: f.inFlight, countedAt: now()})
	return asModel(t, next), cmd
}

// runCmd executes a start command and returns its runDoneMsg.
func runCmd(t *testing.T, cmd tea.Cmd) runDoneMsg {
	t.Helper()
	require.NotNil(t, cmd)
	for _, msg := range flatten(cmd) {
		if done, ok := msg.(runDoneMsg); ok {
			return done
		}
	}
	t.Fatal("no run started")
	return runDoneMsg{}
}

// flatten runs a command, expanding tea.Batch, and collects the messages. A
// command that hasn't returned within a moment is a tick (the refresh, or the
// push box's clock), and is dropped.
func flatten(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	got := make(chan tea.Msg, 1)
	go func() { got <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-got:
	case <-time.After(200 * time.Millisecond):
		return nil
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, c := range batch {
			out = append(out, flatten(c)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

func asModel(t *testing.T, tm tea.Model) Model {
	t.Helper()
	m, ok := tm.(Model)
	require.True(t, ok)
	return m
}

// screen is the screen as text, without its styling.
func screen(m Model) string { return ansi.Strip(m.render()) }

// press is the key press k, as the terminal sends it: a named key, or one
// character (an upper-case letter with shift).
func press(k string) tea.KeyPressMsg {
	switch k {
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	}
	r := []rune(k)[0]
	msg := tea.KeyPressMsg{Code: r, Text: k}
	if r >= 'A' && r <= 'Z' {
		msg.Code, msg.ShiftedCode, msg.Mod = r+('a'-'A'), r, tea.ModShift
	}
	return msg
}

func key(m Model, k string) Model {
	msg := press(k)
	next, _ := m.Update(msg)
	nm, ok := next.(Model)
	if !ok {
		panic("Update returned a non-Model")
	}
	return nm
}

func queueOf(t *testing.T, m Model) []state.QueueEntry {
	t.Helper()
	s, err := state.Load(m.deps.StatePath)
	require.NoError(t, err)
	return s.Queue
}

func TestMark_QueuesNonGreenPRs(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3} // full: nothing starts
	m := load(t, newModel(t, f), f)
	m = key(m, "c") // cursor starts on GHSA-aaaa
	q := queueOf(t, m)
	require.Len(t, q, 1)
	assert.Equal(t, idA, q[0].GHSA)
	assert.Equal(t, []int{1, 3}, q[0].Pending, "the green release-4.1 PR isn't queued")
}

func TestToTop_ReordersTheQueueNotTheRows(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	rowsBefore := m.rows(m.loadState())
	m = key(m, "c")
	m = key(m, "down") // PR rows of GHSA-aaaa
	m = key(m, "down")
	m = key(m, "down")
	m = key(m, "down") // GHSA-dddd
	m = key(m, "c")
	m = key(m, "t") // GHSA-dddd to the top of the queue
	q := queueOf(t, m)
	require.Len(t, q, 2)
	assert.Equal(t, idD, q[0].GHSA)
	m = key(m, "B")
	assert.Equal(t, idA, queueOf(t, m)[0].GHSA)
	assert.Equal(t, rowsBefore, m.rows(m.loadState()), "marking and reordering the queue don't move rows")
}

func TestNothingToRunIsANote(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	for range 6 { // to GHSA-gggg, which has no PRs
		m = key(m, "down")
	}
	m = key(m, "c")
	assert.Empty(t, queueOf(t, m))
	assert.Contains(t, screen(m), "nothing to run")
}

// Review Focus 4: a failed refresh keeps the last good snapshot on screen.
func TestRefreshErrorKeepsTheLastSnapshot(t *testing.T) {
	f := &fakes{snap: snapshot()}
	m := load(t, newModel(t, f), f)
	next, _ := m.Update(snapMsg{snap: source.Snapshot{Err: errors.New("API rate limit exceeded")}})
	m = asModel(t, next)
	v := screen(m)
	assert.Contains(t, v, idA)
	assert.Contains(t, v, "API rate limit exceeded")
}

func TestStartingARunShowsThePushBox(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 0}
	m := load(t, newModel(t, f), f)
	m = key(m, "c")
	assert.NotContains(t, screen(m), "touch it", "runs only start after a fresh count")
	m = load(t, m, f)
	v := screen(m)
	assert.Contains(t, v, "Starting CI for "+idA+"…")
	assert.Contains(t, v, "If your YubiKey is blinking, touch it.")
	assert.Contains(t, v, "0:00 so far · gives up after 25:00")
	assert.Contains(t, v, "esc cancel")

	m = key(m, "l")
	assert.Contains(t, screen(m), "touch it", "the box shows on the checklist screen too")
	assert.NotContains(t, screen(m), "esc cancel", "where esc goes back")
}

// The push box's clock ticks while its start runs, and only then.
func TestPushBoxClockTicks(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 0}
	m := key(load(t, newModel(t, f), f), "c")
	m, cmd := loadCmd(t, m, f)
	done := runCmd(t, cmd)

	next, tick := m.Update(runTickMsg{since: m.runningSince})
	assert.NotNil(t, tick, "ticks again while the start runs")
	_, tick = asModel(t, next).Update(runTickMsg{since: m.runningSince.Add(-time.Minute)})
	assert.Nil(t, tick, "a tick from an earlier start stops")

	next, _ = m.Update(done)
	m = asModel(t, next)
	assert.NotContains(t, screen(m), "touch it")
	_, tick = m.Update(runTickMsg{since: m.runningSince})
	assert.Nil(t, tick, "no ticks once it's done")
}

// esc on the main screen cancels the start under way: what hadn't started
// records why, and the box goes.
func TestEscCancelsTheStart(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 0}
	m := key(load(t, newModel(t, f), f), "c")
	m, cmd := loadCmd(t, m, f)
	m = key(m, "esc")
	assert.Contains(t, screen(m), "stopping the start for "+idA)

	done := runCmd(t, cmd)
	assert.Empty(t, f.runs, "ghsa-ci.sh doesn't run once cancelled")
	require.ErrorIs(t, done.err, errStopped)
	next, _ := m.Update(done)
	m = asModel(t, next)
	v := screen(m)
	assert.NotContains(t, v, "touch it")
	assert.Contains(t, v, idA+": stopped from the screen")
	assert.Equal(t, "stopped from the screen", stateOf(t, m).Failures[idA][1])
}

// Review #1: after a run, nothing more starts until a fresh in-flight count.
func TestCapWaitsForAFreshCount(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 1}
	m := load(t, newModel(t, f), f)
	m = key(m, "c") // GHSA-aaaa: PRs 1 and 3 aren't green
	m, cmd := loadCmd(t, m, f)
	done := runCmd(t, cmd)
	assert.Equal(t, []int{1, 3}, done.prs)
	next, _ := m.Update(runDoneMsg{ghsa: idA, prs: done.prs, startedAt: done.startedAt, results: []runner.Result{
		{GHSA: idA, ForkPR: 1, HeadSHA: h1, BaseSHA: "b", MirrorBranch: "ghsa-aaaa-bbbb-cccc/main-pr1", Action: "updated"},
		{GHSA: idA, ForkPR: 3, HeadSHA: h1, BaseSHA: "b", MirrorBranch: "ghsa-aaaa-bbbb-cccc/release-4.0-pr3", Action: "updated"},
	}})
	m = asModel(t, next)
	assert.Empty(t, m.running, "no new start from the stale count")
	assert.Contains(t, screen(m), "running 3/3")
}

// Review #4: a red run on the current head and base is re-run through the API;
// a running one is adopted. Neither goes through ghsa-ci.sh.
func TestRerunsRedAndAdoptsRunning(t *testing.T) {
	snap := snapshot()
	a := &snap.Advisories[0]
	a.PRs[0].CI = model.CI{State: model.CIRed, RunID: 9, RunHeadSHA: h1, MergedBaseSHA: "basebase", CurrentBaseSHA: "basebase", StartedAt: now().Add(-time.Hour)}
	a.PRs[2].CI = model.CI{State: model.CIRunning, RunID: 11, RunHeadSHA: h1, CurrentBaseSHA: "relbase", StartedAt: now().Add(-time.Minute)}
	f := &fakes{snap: snap}
	m := load(t, newModel(t, f), f)
	m = key(m, "c")
	m, cmd := loadCmd(t, m, f)
	done := runCmd(t, cmd)
	assert.Equal(t, []int64{9}, f.reruns)
	assert.Empty(t, f.runs, "ghsa-ci.sh isn't needed")
	_, _ = m.Update(done)
	s, err := state.Load(f.statePath)
	require.NoError(t, err)
	require.Len(t, s.InFlight, 2)
	assert.Equal(t, int64(9), s.Bases["ghsa-aaaa-bbbb-cccc/main-pr1"].RunID)
	assert.Equal(t, int64(11), s.Bases["ghsa-aaaa-bbbb-cccc/release-4.0-pr3"].RunID)
	assert.ElementsMatch(t, []int{1, 3}, s.Queue[0].Started)
}

// Review #3: PRs the script started before failing are in flight; the rest fail.
func TestPartialScriptFailure(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	m = key(m, "c")
	next, _ := m.Update(runDoneMsg{ghsa: idA, prs: []int{1, 3}, startedAt: now(), err: errors.New("PR head moved while running; try again"),
		results: []runner.Result{{GHSA: idA, ForkPR: 1, HeadSHA: h1, BaseSHA: "b", MirrorBranch: "ghsa-aaaa-bbbb-cccc/main-pr1", Action: "updated"}}})
	asModel(t, next)
	s, err := state.Load(f.statePath)
	require.NoError(t, err)
	require.Len(t, s.InFlight, 1)
	assert.Equal(t, 1, s.InFlight[0].PR)
	assert.Equal(t, "PR head moved while running; try again", s.Failures[idA][3])
	assert.NotContains(t, s.Failures[idA], 1)
}

// Review #7: why a PR couldn't start shows on its row.
func TestStartFailureShowsOnTheRow(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	m = key(m, "c")
	next, _ := m.Update(runDoneMsg{ghsa: idA, prs: []int{1}, startedAt: now(), err: errors.New("SSH to github.com failed")})
	m = asModel(t, next)
	assert.Contains(t, screen(m), "start failed: SSH to github.com failed")
}

// Review #8: an advisory whose runs all failed to start gets no comment.
func TestNoReportWhenNothingStarted(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	m = key(m, "c")
	next, _ := m.Update(runDoneMsg{ghsa: idA, prs: []int{1, 3}, startedAt: now(), err: errors.New("SSH to github.com failed")})
	m = asModel(t, next)
	_, cmd := loadCmd(t, m, f)
	flatten(cmd)
	assert.Empty(t, f.reported)
	assert.Empty(t, queueOf(t, m), "unmarked")
}

// Review #11: reporting doesn't hold the state lock across the network call.
func TestReportReleasesTheStateLock(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	m = key(m, "c")
	next, _ := m.Update(runDoneMsg{ghsa: idA, prs: []int{1, 3}, startedAt: now().Add(-time.Hour), results: []runner.Result{
		{GHSA: idA, ForkPR: 1, HeadSHA: h1, BaseSHA: "b", MirrorBranch: "ghsa-aaaa-bbbb-cccc/main-pr1", Action: "updated"},
	}})
	m = asModel(t, next)
	// The main PR's (red) run started after the flight, so it's over.
	f.snap.Advisories[0].PRs[0].CI.StartedAt = now()
	_, cmd := loadCmd(t, m, f)
	flatten(cmd)
	require.Equal(t, []string{idA}, f.reported)
	assert.False(t, f.lockedInRep)
}

// Review #12: the cursor stays on its advisory when marking re-sorts the rows.
func TestCursorFollowsItsAdvisory(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	for range 4 {
		m = key(m, "down")
	}
	sel, ok := m.selected()
	require.True(t, ok)
	require.Equal(t, idD, sel.adv.ID)
	m = key(m, "c") // GHSA-dddd moves to the top of the list
	sel, ok = m.selected()
	require.True(t, ok)
	assert.Equal(t, idD, sel.adv.ID)
}

// Review #6: x forgets a stuck advisory's flights.
func TestClearFlightsKey(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	require.NoError(t, state.Update(f.statePath, func(s *state.State) error {
		s.InFlight = []state.Flight{{GHSA: idA, PR: 1, HeadSHA: h1, StartedAt: now()}}
		return nil
	}))
	key(m, "x")
	s, err := state.Load(f.statePath)
	require.NoError(t, err)
	assert.Empty(t, s.InFlight)
}

func TestRunDoneRecordsFlightsAndFailures(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	m = key(m, "c")
	next, _ := m.Update(runDoneMsg{ghsa: idA, prs: []int{1, 3}, startedAt: now(), results: []runner.Result{
		{GHSA: idA, ForkPR: 1, HeadSHA: h1, BaseSHA: "b", MirrorBranch: "ghsa-aaaa-bbbb-cccc/main-pr1", Action: "updated"},
	}})
	m = asModel(t, next)
	s, err := state.Load(m.deps.StatePath)
	require.NoError(t, err)
	require.Len(t, s.InFlight, 1)
	assert.Equal(t, 1, s.InFlight[0].PR)
	assert.NotContains(t, screen(m), "touch YubiKey")

	next, _ = m.Update(runDoneMsg{ghsa: idA, prs: []int{3}, err: errors.New("SSH to github.com failed")})
	m = asModel(t, next)
	s, err = state.Load(m.deps.StatePath)
	require.NoError(t, err)
	assert.Equal(t, "SSH to github.com failed", s.Failures[idA][3])
}

func TestMakeForkAsksFirst(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	for range 6 {
		m = key(m, "down")
	}
	m = key(m, "f")
	assert.Contains(t, screen(m), "make a fork for GHSA-gggg-hhhh-iiii? y/n")
	m = key(m, "n")
	assert.Empty(t, f.forks)
	m = key(m, "f")
	_, cmd := m.Update(press("y"))
	require.NotNil(t, cmd)
	cmd()
	assert.Equal(t, []string{"GHSA-gggg-hhhh-iiii"}, f.forks)
}

// b opens the selected row in the browser: an advisory row its advisory, a PR
// row its PR.
func TestOpenAdvisoryAndPR(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	m = key(m, "b")
	m = key(m, "down") // main PR row
	m = key(m, "b")
	m = key(m, "down") // release-4.1 PR row
	key(m, "b")
	assert.Equal(t, []string{"https://adv/a", "https://pr/a1", "https://pr/a2"}, f.opened)
	assert.Empty(t, f.sessions, "b doesn't open a Claude session")
}

// enter opens the selected advisory's Claude session, from its PR rows too.
func TestEnterOpensTheSession(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	m = key(m, "down") // main PR row
	m = pressEnter(t, m)
	require.Len(t, f.sessions, 1)
	assert.Equal(t, idA, f.sessions[0].id)
	assert.Empty(t, f.opened, "enter doesn't open the browser")
	assert.Contains(t, screen(m), "Started Claude on "+idA)
}

// c marks an advisory for CI, and unmarks it once it's marked.
func TestMarkToggles(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	m = key(m, "c")
	require.Len(t, queueOf(t, m), 1)
	m = key(m, "c")
	assert.Empty(t, queueOf(t, m))
	assert.Contains(t, screen(m), idA+": unmarked")
	m = key(m, "c")
	assert.Len(t, queueOf(t, m), 1, "and marks it again")
}

// Letters are for actions only: j and k don't move.
func TestJKDontMove(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	before := selectedRow(t, m)
	m = key(m, "j")
	assert.Equal(t, before, selectedRow(t, m))
	m = key(m, "down")
	m = key(m, "k")
	assert.NotEqual(t, before, selectedRow(t, m))
}

// The help names the selected row's keys first, then the screen's.
func TestHelpFollowsTheSelection(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	assert.Equal(t, []string{advisoryHelp, screenHelp}, m.help())
	m = key(m, "down") // main PR row
	assert.Equal(t, []string{prHelp, screenHelp}, m.help())
	for range 5 { // to GHSA-gggg, which has no fork
		m = key(m, "down")
	}
	assert.Equal(t, []string{advisoryHelp + forkHelp, screenHelp}, m.help())
}

// R posts the selected advisory's current CI results straight away, without
// re-running anything or touching the queue.
func TestReportNowPostsCurrentResults(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	_, cmd := m.Update(press("R")) // cursor on GHSA-aaaa, which has runs
	flatten(cmd)
	assert.Equal(t, []string{idA}, f.reported)
	assert.Empty(t, f.runs)
	assert.Empty(t, f.reruns)
	assert.Empty(t, queueOf(t, m))
}

func TestReportNowNeedsARun(t *testing.T) {
	snap := snapshot()
	snap.Advisories[1].PRs[0].CI = model.CI{} // GHSA-dddd: never run
	f := &fakes{snap: snap, inFlight: 3}
	m := load(t, newModel(t, f), f)
	for range 4 {
		m = key(m, "down")
	}
	next, cmd := m.Update(press("R"))
	m = asModel(t, next)
	flatten(cmd)
	assert.Empty(t, f.reported)
	assert.Contains(t, screen(m), "no CI has run yet")
}

// R on a queued advisory reports but leaves it queued.
func TestReportNowKeepsTheQueue(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	m = key(m, "c")
	_, cmd := m.Update(press("R"))
	flatten(cmd)
	assert.Equal(t, []string{idA}, f.reported)
	assert.NotEmpty(t, queueOf(t, m))
}

const idG = "GHSA-gggg-hhhh-iiii"

// setState writes the release set (and sort) into the model's state file.
func setState(t *testing.T, m Model, set []string, sort string) {
	t.Helper()
	require.NoError(t, state.Update(m.deps.StatePath, func(s *state.State) error {
		s.Set, s.Sort = set, sort
		return nil
	}))
}

func stateOf(t *testing.T, m Model) *state.State {
	t.Helper()
	s, err := state.Load(m.deps.StatePath)
	require.NoError(t, err)
	return s
}

// selectedRow is the row under the cursor, which must be selectable.
func selectedRow(t *testing.T, m Model) row {
	t.Helper()
	sel, ok := m.selected()
	require.True(t, ok)
	return sel
}

func TestToggleSet(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	m = key(m, "down") // idA's main PR
	before := screen(m)
	require.NotContains(t, before, "RELEASE SET")

	m = key(m, "p")
	assert.Equal(t, []string{idA}, stateOf(t, m).Set)
	v := screen(m)
	assert.Contains(t, v, "RELEASE SET · 1 picked")
	assert.Contains(t, v, "OTHER DRAFTS · 2")
	rows := m.rows(stateOf(t, m))
	first := slices.IndexFunc(rows, func(r row) bool { return r.selectable() })
	require.GreaterOrEqual(t, first, 0)
	assert.Equal(t, idA, rows[first].adv.ID, "idA tops the screen")
	assert.Equal(t, 1, rows[first].pos)
	sel := selectedRow(t, m)
	assert.Equal(t, idA, sel.adv.ID)
	assert.Equal(t, 0, sel.pr, "still on the same PR row")

	m = key(m, "p")
	assert.Empty(t, stateOf(t, m).Set)
	assert.Equal(t, before, screen(m), "an empty set looks as it did")
}

func TestMoveInSet(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := newModel(t, f)
	setState(t, m, []string{idA, idD}, "")
	m = load(t, m, f)
	require.Equal(t, idA, selectedRow(t, m).adv.ID)

	m = key(m, "J")
	assert.Equal(t, []string{idD, idA}, stateOf(t, m).Set)
	assert.Equal(t, idA, selectedRow(t, m).adv.ID, "the cursor follows idA")
	m = key(m, "K")
	assert.Equal(t, []string{idA, idD}, stateOf(t, m).Set)

	m.selID, m.selPR = idG, -1
	m = key(m, "J")
	assert.Equal(t, []string{idA, idD}, stateOf(t, m).Set)
	assert.Contains(t, screen(m), idG+" is not in the release set")
}

func TestSortCycles(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	m = key(m, "S")
	assert.Equal(t, "pr-age", stateOf(t, m).Sort)
	m = key(m, "S")
	assert.Equal(t, "contributor", stateOf(t, m).Sort)

	again := load(t, New(m.deps), f)
	headings := func(m Model) []string {
		var out []string
		for _, r := range m.rows(stateOf(t, m)) {
			if r.kind == rowHeading {
				out = append(out, r.text)
			}
		}
		return out
	}
	// GHSA-dddd's only PR has no author, so it groups with GHSA-gggg.
	assert.Equal(t, []string{"mallory-fixer", "no PRs yet"}, headings(again), "a new Model reads the sort back")

	setState(t, m, []string{idA}, "contributor")
	assert.Equal(t, []string{"RELEASE SET · 1 picked · rehearsal not run", "OTHER DRAFTS · 2", "no PRs yet"}, headings(m))
	setState(t, m, []string{idD}, "contributor")
	assert.Contains(t, headings(m), "no PRs yet  (1 in set)")
	setState(t, m, nil, "contributor")

	m = key(m, "S")
	assert.Empty(t, stateOf(t, m).Sort)
	assert.Empty(t, headings(m))
}

func TestCursorSkipsHeaders(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := newModel(t, f)
	setState(t, m, []string{idD}, "contributor")
	m = load(t, m, f)
	rows := m.rows(stateOf(t, m))
	want := make([]row, 0, len(rows))
	got := make([]row, 0, len(rows))
	for _, r := range rows {
		if r.selectable() {
			want = append(want, r)
		}
	}
	require.Less(t, len(want), len(rows), "there are header rows to skip")

	m = key(m, "up") // already at the top
	for range rows {
		got = append(got, selectedRow(t, m))
		m = key(m, "down")
	}
	assert.Equal(t, want, got[:len(want)], "down visits every advisory and PR row, and nothing else")
	for _, r := range got[len(want):] {
		assert.Equal(t, want[len(want)-1], r, "down stops at the bottom")
	}
	for range rows {
		m = key(m, "up")
		assert.True(t, selectedRow(t, m).selectable())
	}
	assert.Equal(t, want[0], selectedRow(t, m), "up stops at the top")
}

// Review Focus #3: a failed fetch never shrinks the set.
func TestPruneOnlyOnGoodFetch(t *testing.T) {
	snap := snapshot()
	snap.Advisories = slices.DeleteFunc(snap.Advisories, func(a model.Advisory) bool { return a.ID == idD })
	f := &fakes{snap: snap, inFlight: 3}
	m := newModel(t, f)
	setState(t, m, []string{idA, idD}, "")

	bad := snap
	bad.Err = errors.New("API rate limit exceeded")
	next, _ := m.Update(snapMsg{snap: bad, countedAt: now()})
	m = asModel(t, next)
	assert.Equal(t, []string{idA, idD}, stateOf(t, m).Set)

	m = load(t, m, f)
	assert.Equal(t, []string{idA}, stateOf(t, m).Set)
	assert.Contains(t, screen(m), "GHSA-dddd-eeee-ffff left the release set: no longer a draft")
}

// setReport is a rehearsal of [idD, idA] in which idA collides with idD on
// two branches. Its heads are the snapshot's, so its record is current.
func setReport() rehearse.Report {
	return rehearse.Report{
		At:    now(),
		Heads: map[string]string{idD + "#1": h1, idA + "#1": h1, idA + "#2": h1, idA + "#3": h1},
		Bases: map[string]string{"main": "m1", "release-4.1": "r1", "release-4.0": "r0"},
		Outcomes: []rehearse.Outcome{
			{GHSA: idD, Kind: rehearse.Clean},
			{GHSA: idA, Kind: rehearse.Collides, With: 1, Conflicts: map[string][]string{
				"release-4.1": {"c.go"},
				"main":        {"a.go", "b.go"},
			}},
		},
	}
}

// pressM sends M and returns the model and the command it produced.
func pressM(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(press("M"))
	return asModel(t, next), cmd
}

// runRehearsal runs a rehearsal from the screen to the end.
func runRehearsal(t *testing.T, m Model) Model {
	t.Helper()
	m, cmd := pressM(t, m)
	require.NotNil(t, cmd)
	next, _ := m.Update(cmd())
	return asModel(t, next)
}

func TestRehearseKey(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3, rehearseRep: setReport()}
	m := newModel(t, f)
	setState(t, m, []string{idD, idA}, "")
	m, cmd := pressM(t, m)
	assert.Nil(t, cmd, "before the first snapshot, the set has no advisories")
	assert.Contains(t, screen(m), "no snapshot yet; wait for the first fetch")
	assert.NotContains(t, screen(m), "the release set is empty")

	m = load(t, m, f)
	setState(t, m, nil, "")
	m = key(m, "M")
	assert.Contains(t, screen(m), "the release set is empty")
	assert.Empty(t, f.rehearsals)

	setState(t, m, []string{idD, idA}, "")
	m, cmd = pressM(t, m)
	require.NotNil(t, cmd)
	assert.Contains(t, screen(m), "rehearsing…")
	m, again := pressM(t, m)
	assert.Nil(t, again)
	assert.Contains(t, screen(m), "already rehearsing")

	next, _ := m.Update(cmd())
	m = asModel(t, next)
	assert.Equal(t, [][]string{{idD, idA}}, f.rehearsals, "the set's advisories, in set order")
	assert.NotContains(t, screen(m), "rehearsing…")
	assert.Equal(t, setReport().Record(), stateOf(t, m).Rehearsal)
}

func TestReleaseSessionKey(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := newModel(t, f)
	setState(t, m, []string{idD, idA}, "")
	next, cmd := m.Update(press("A"))
	m = asModel(t, next)
	assert.Nil(t, cmd, "before the first snapshot, the set has no advisories")
	assert.Contains(t, screen(m), "no snapshot yet; wait for the first fetch")
	assert.NotContains(t, screen(m), "the release set is empty")

	m = load(t, m, f)
	setState(t, m, nil, "")
	next, cmd = m.Update(press("A"))
	m = asModel(t, next)
	assert.Nil(t, cmd)
	assert.Contains(t, screen(m), "the release set is empty")
	assert.Empty(t, f.releaseSessions)

	setState(t, m, []string{idD, idA}, "")
	next, cmd = m.Update(press("A"))
	require.NotNil(t, cmd)
	next, _ = asModel(t, next).Update(cmd())
	m = asModel(t, next)
	assert.Equal(t, [][]string{{idD, idA}}, f.releaseSessions, "the set's advisories, in set order")
	assert.Contains(t, screen(m), "Started Claude on release-set")
}

func TestRehearseFails(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3, rehearseErr: errors.New("fetching main: exit status 128")}
	m := newModel(t, f)
	prev := &model.Rehearsal{At: now().Add(-time.Hour), Order: []string{idA}, Results: map[string]string{idA: "clean"}}
	require.NoError(t, state.Update(m.deps.StatePath, func(s *state.State) error {
		s.Set, s.Rehearsal = []string{idA}, prev
		return nil
	}))
	m = load(t, m, f)
	m = runRehearsal(t, m)
	v := screen(m)
	assert.Contains(t, v, "fetching main: exit status 128")
	assert.NotContains(t, v, "rehearsing…")
	assert.Equal(t, prev, stateOf(t, m).Rehearsal)
}

func TestRaisingTheCapStartsAfterAFreshCount(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3} // full at the default cap of 3
	m := load(t, newModel(t, f), f)
	m = key(m, "c")
	m = load(t, m, f)
	require.Empty(t, m.running, "no slot free at 3/3")
	next, cmd := m.Update(press("+"))
	m = asModel(t, next)
	assert.Contains(t, screen(m), "running 3/4")
	assert.Empty(t, m.running, "starts wait for a fresh count")
	require.NotNil(t, cmd, "raising the cap fetches a fresh count")
	_, cmd = loadCmd(t, m, f)
	assert.Equal(t, []int{1}, runCmd(t, cmd).prs, "one slot frees one PR")
}

func TestLoweringTheCapToZeroPausesStarts(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 0}
	m := load(t, newModel(t, f), f)
	for range 4 { // one past zero: the cap stops there
		m = key(m, "-")
	}
	assert.Contains(t, screen(m), "running 0/0 (paused)")
	m = key(m, "c")
	m = load(t, m, f)
	assert.Empty(t, m.running, "nothing starts at a cap of 0")
	assert.Len(t, queueOf(t, m), 1, "the advisory stays queued")
}

func TestFailedFetchIsTriedAgainSoon(t *testing.T) {
	f := &fakes{snap: snapshot()}
	m := newModel(t, f)
	failed := snapMsg{snap: source.Snapshot{Err: errors.New("listing jobs of run 1: 502 Server Error")}}
	next, cmd := m.Update(failed)
	m = asModel(t, next)
	assert.Contains(t, screen(m), "502 Server Error (trying again in 30s)")
	require.NotNil(t, cmd, "a retry is scheduled")
	next, cmd = m.Update(failed)
	m = asModel(t, next)
	assert.Nil(t, cmd, "one retry waits at a time")
	next, cmd = m.Update(retryMsg{})
	m = asModel(t, next)
	require.NotNil(t, cmd, "the retry fetches")
	m = load(t, m, f)
	assert.Contains(t, screen(m), idA)
	assert.NotContains(t, screen(m), "trying again")
}

// tab jumps to the next section's first advisory, and shift+tab back, both
// wrapping; with one section, they stay put.
func TestTabMovesBetweenSections(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	before := selectedRow(t, m)
	assert.Equal(t, before, selectedRow(t, key(m, "tab")), "one section")
	assert.NotContains(t, m.help()[1], "tab")

	setState(t, m, []string{idD}, "contributor")
	m = load(t, m, f)
	// The set (idD), then the other drafts by contributor: mallory-fixer
	// (idA), then no PRs yet (gggg). The other drafts' own heading has no rows.
	at := func(m Model) string { return selectedRow(t, m).adv.ID }
	assert.Equal(t, idA, at(m), "the cursor stays on idA, now under mallory-fixer")
	m = key(m, "tab")
	assert.Equal(t, "GHSA-gggg-hhhh-iiii", at(m))
	m = key(m, "tab")
	assert.Equal(t, idD, at(m), "wraps to the top")
	m = key(m, "down") // idD's PR row: still the set
	m = key(m, "tab")
	assert.Equal(t, idA, at(m))
	assert.Equal(t, -1, selectedRow(t, m).pr, "the advisory's own row")
	m = key(m, "shift+tab")
	assert.Equal(t, idD, at(m))
	m = key(m, "shift+tab")
	assert.Equal(t, "GHSA-gggg-hhhh-iiii", at(m), "wraps to the bottom")
	assert.True(t, strings.HasPrefix(m.help()[1], "tab/↑↓ move · "))
}

// c on a PR row queues that PR alone, green or not, and again unmarks it.
func TestMarkPR_QueuesThatPRAlone(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	m = key(m, "down")
	m = key(m, "down") // idA's release-4.1 PR, #2: green on its head
	m = key(m, "c")
	assert.Equal(t, []state.QueueEntry{{GHSA: idA, Pending: []int{2}}}, queueOf(t, m))
	assert.Contains(t, screen(m), idA+" #2: queued for CI")

	m = key(m, "down") // #3, never run
	m = key(m, "c")
	assert.Equal(t, []int{2, 3}, queueOf(t, m)[0].Pending)
	m = key(m, "c")
	assert.Equal(t, []int{2}, queueOf(t, m)[0].Pending, "c again unmarks only that PR")
	assert.Contains(t, screen(m), idA+" #3: unmarked")

	m = key(m, "up")
	m = key(m, "c")
	assert.Empty(t, queueOf(t, m), "with nothing left, the advisory leaves the queue")
}

// A PR the tool is running isn't queued again until its run finishes.
func TestMarkPR_NotWhileItsRunRuns(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	require.NoError(t, state.Update(m.deps.StatePath, func(s *state.State) error {
		s.InFlight = []state.Flight{{GHSA: idA, PR: 1, HeadSHA: h1, StartedAt: now()}}
		return nil
	}))
	m = key(key(m, "down"), "c") // #1
	assert.Empty(t, queueOf(t, m))
	assert.Contains(t, screen(m), idA+" #1: the run it started hasn't finished")
}

// The start a PR row's c asks for runs ghsa-ci.sh on that PR, though it's green.
func TestMarkPR_StartsThroughTheScript(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 0}
	m := load(t, newModel(t, f), f)
	m = key(key(key(m, "down"), "down"), "c") // #2, green
	_, cmd := loadCmd(t, m, f)
	runCmd(t, cmd)
	assert.Equal(t, [][]int{{2}}, f.runs)
}

// The trap: c on an advisory waiting only on runs it started used to unmark
// it, dropping the report. Now it queues the PRs that need CI, onto the same
// entry; c unmarks only PRs still waiting to start.
func TestMarkWhileWaitingOnRuns(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	require.NoError(t, state.Update(m.deps.StatePath, func(s *state.State) error {
		s.Queue = []state.QueueEntry{{GHSA: idA, Started: []int{1}}}
		s.InFlight = []state.Flight{{GHSA: idA, PR: 1, HeadSHA: h1, StartedAt: now()}}
		return nil
	}))
	m = key(m, "c")
	assert.Equal(t, []state.QueueEntry{{GHSA: idA, Pending: []int{3}, Started: []int{1}}}, queueOf(t, m),
		"#3 queued; #1 still runs on its head; #2 is green")

	m = key(m, "c")
	assert.Equal(t, []state.QueueEntry{{GHSA: idA, Started: []int{1}}}, queueOf(t, m),
		"unmarking keeps the entry, to report #1")
	assert.Contains(t, screen(m), idA+": unmarked; runs already started carry on")
}

// A PR row says when it's queued, or when the tool has started its CI.
func TestPRRowsShowTheirQueueState(t *testing.T) {
	f := &fakes{snap: snapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	require.NoError(t, state.Update(m.deps.StatePath, func(s *state.State) error {
		s.Queue = []state.QueueEntry{{GHSA: idA, Pending: []int{3}, Started: []int{1}}}
		s.InFlight = []state.Flight{{GHSA: idA, PR: 1, HeadSHA: h1, StartedAt: now()}}
		return nil
	}))
	v := screen(m)
	assert.Contains(t, v, "\n                         CI started          main         #1 ")
	assert.Contains(t, v, "\n                         queued for CI       release-4.0  #3 ")
	assert.Contains(t, v, "\n                                             release-4.1  #2 ", "#2: neither")

	setState(t, m, []string{idA}, "")
	// In the set, it moves right with the STATE column, and the branch with
	// the fork cell.
	assert.Contains(t, screen(m), "\n"+strings.Repeat(" ", 28)+"queued for CI"+strings.Repeat(" ", 76-28-13)+"release-4.0  #3 ")
}

// publicSnapshot is snapshot with two low advisories: GHSA-pppp-pppp-pppp is
// fixed in public, and GHSA-ffff-ffff-ffff has no fork and no public PR. They
// sort after the others, in this order.
func publicSnapshot() source.Snapshot {
	snap := snapshot()
	snap.Advisories = append(snap.Advisories,
		model.Advisory{ID: "GHSA-pppp-pppp-pppp", Severity: model.SeverityLow, URL: "https://adv/p", PRRepo: "o/up",
			PRs: []model.FixPR{{Number: 12345, Base: "main", HeadSHA: h1, Public: true, URL: "https://pr/p1"}}},
		model.Advisory{ID: "GHSA-ffff-ffff-ffff", Severity: model.SeverityLow, URL: "https://adv/f"},
	)
	return snap
}

// selectID moves the cursor down to the advisory row of id.
func selectID(t *testing.T, m Model, id string) Model {
	t.Helper()
	for range 20 {
		if r := selectedRow(t, m); r.kind == rowAdvisory && r.adv.ID == id {
			return m
		}
		m = key(m, "down")
	}
	require.FailNow(t, "no row for "+id)
	return m
}

// An advisory fixed in public runs CI upstream: the CI keys say so and change
// nothing, and its help leaves them out.
func TestPublicAdvisoryHasNoCIKeys(t *testing.T) {
	f := &fakes{snap: publicSnapshot(), inFlight: 0}
	m := load(t, newModel(t, f), f)
	m = selectID(t, m, "GHSA-pppp-pppp-pppp")
	assert.Equal(t, []string{publicHelp, screenHelp}, m.help())
	for _, k := range []string{"c", "t", "B", "R", "x"} {
		m = key(m, k)
		assert.Contains(t, screen(m), "GHSA-pppp-pppp-pppp is fixed in public: its CI runs upstream on every push", k)
	}
	assert.Empty(t, queueOf(t, m))
	assert.Empty(t, f.reported)
	m = key(m, "down") // its PR row
	assert.Equal(t, []string{publicPRHelp, screenHelp}, m.help())
	key(m, "b")
	assert.Equal(t, []string{"https://pr/p1"}, f.opened)
}

// A low advisory is never offered a fork.
func TestLowAdvisoryGetsNoFork(t *testing.T) {
	f := &fakes{snap: publicSnapshot(), inFlight: 3}
	m := load(t, newModel(t, f), f)
	m = selectID(t, m, "GHSA-ffff-ffff-ffff")
	assert.Equal(t, []string{advisoryHelp, screenHelp}, m.help())
	m = key(m, "f")
	assert.Empty(t, m.confirmFork)
	assert.Contains(t, screen(m), "GHSA-ffff-ffff-ffff is low severity: its fix goes in a public PR, not a fork")
	assert.Contains(t, screen(m), "no public PR")
	assert.Empty(t, f.forks)
}
