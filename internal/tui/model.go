// Package tui is ghsa-manager's interactive screen (layout A): every draft
// advisory with its fix PRs, CI and reviews, and a CI queue run a few PRs at a
// time.
package tui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Joibel/ghsa-manager/internal/mirror"
	"github.com/Joibel/ghsa-manager/internal/model"
	"github.com/Joibel/ghsa-manager/internal/queue"
	"github.com/Joibel/ghsa-manager/internal/rehearse"
	"github.com/Joibel/ghsa-manager/internal/releaseset"
	"github.com/Joibel/ghsa-manager/internal/render"
	"github.com/Joibel/ghsa-manager/internal/runner"
	"github.com/Joibel/ghsa-manager/internal/source"
	"github.com/Joibel/ghsa-manager/internal/state"
)

const (
	// runTimeout bounds a ghsa-ci.sh run, which can wait minutes for GitHub
	// to rebuild merge commits.
	runTimeout = 25 * time.Minute
	// callTimeout bounds a single re-run or report call.
	callTimeout = 2 * time.Minute
	// fetchRetry is how soon a failed fetch is tried again, rather than at the
	// next refresh: at startup there is nothing else to show.
	fetchRetry = 30 * time.Second
)

// Deps is everything the screen does outside itself. cmd wires the real
// GitHub, runner and reporter; tests pass fakes.
type Deps struct {
	Fetch    func(ctx context.Context, recordedBases map[string]model.RecordedBase) source.Snapshot
	InFlight func(ctx context.Context) (int, error)
	Run      func(ctx context.Context, ghsa string, prs []int) ([]runner.Result, error)
	Rerun    func(ctx context.Context, runID int64) error
	Report   func(ctx context.Context, s *state.State, a model.Advisory) error
	MakeFork func(ctx context.Context, ghsa string) error
	// RequestCVE asks GitHub for a CVE and records the request in the state
	// file. Its error names the advisory.
	RequestCVE func(ctx context.Context, ghsa string) error
	// OpenSession opens the advisory's Claude session in tmux, given its open
	// checklist items, and returns a line saying what it did.
	OpenSession func(ctx context.Context, a model.Advisory, open []model.Item) (string, error)
	// OpenReleaseSession opens the release set's Claude session in tmux, given
	// the set's advisories in order, and returns a line saying what it did.
	OpenReleaseSession func(ctx context.Context, set []model.Advisory) (string, error)
	// Rehearse merges the release set's advisories, in order, in the private
	// rehearsal repository and reports how each fared.
	Rehearse  func(ctx context.Context, set []model.Advisory) (rehearse.Report, error)
	Open      func(url string) error
	Now       func() time.Time
	StatePath string
	// Repo is the upstream repository, owner/name, for the header.
	Repo    string
	Refresh time.Duration
	// MaxRuns is the cap on in-flight mirror CI runs the screen starts with.
	MaxRuns int
	// Supported is how many supported release branches the checklist expects.
	Supported int
}

// Model is the screen's state.
type Model struct {
	// lastReport is the last rehearsal run on this screen, with its conflict
	// paths. It's kept in memory only: the state file gets its Record.
	lastReport *rehearse.Report
	countedAt  time.Time
	snap       source.Snapshot
	// running is the advisory whose start is in progress, if any. Only one runs
	// at a time, so a YubiKey touch is never ambiguous. runningSince is when it
	// began, for the push box's clock, and cancelRun stops it.
	running      string
	runningSince time.Time
	cancelRun    context.CancelFunc
	// bg is the terminal's background colour, once it reports it: the tints
	// are shades of it.
	bg          color.Color
	confirmFork string
	err         string
	// selID and selPR are the selected row: an advisory, and its PR index or -1.
	// The cursor follows them when rows re-sort.
	selID string
	// listID is the advisory on the checklist screen; "" means the main
	// screen. listCursor is the checklist line selected.
	listID string
	// status is the last thing that happened, for the status line.
	status         string
	deps           Deps
	selPR          int
	listCursor     int
	mirrorInFlight int
	// maxRuns is the cap on in-flight mirror CI runs: Deps.MaxRuns at first,
	// then changed with + and -. At 0 nothing new starts.
	maxRuns int
	// width is the terminal's, for trimming titles; 0 until known.
	width int
	// height is the terminal's, for scrolling the rows; 0 until known.
	height int
	// confirmCVE is true while the checklist screen asks before requesting a
	// CVE for listID.
	confirmCVE bool
	// rehearsing is true while a rehearsal runs.
	rehearsing bool
	// retrying is true while a retry of a failed fetch is waiting, so failures
	// meanwhile don't stack up more.
	retrying bool
	// lightBg is whether bg is light.
	lightBg bool
}

// flight is a CI run re-run or adopted without ghsa-ci.sh.
type flight struct {
	startedAt          time.Time
	branch, head, base string
	pr                 int
	runID              int64
}

type (
	snapMsg struct {
		countedAt time.Time
		snap      source.Snapshot
		inFlight  int
	}
	runDoneMsg struct {
		startedAt time.Time
		err       error
		ghsa      string
		prs       []int // the PRs given to ghsa-ci.sh
		results   []runner.Result
		flights   []flight
	}
	rehearseDoneMsg struct {
		err error
		rep rehearse.Report
	}
	noteMsg    string
	tickMsg    time.Time
	retryMsg   struct{}
	runTickMsg struct{ since time.Time }
)

// rowKind is what a screen line is. Only advisory and PR rows can be selected.
type rowKind int

const (
	rowAdvisory rowKind = iota
	rowPR
	// rowHeading is a section or contributor group heading: text.
	rowHeading
	// rowColumns is a column heading line: text.
	rowColumns
	// rowConflict is one branch a set entry failed on and its conflicted
	// paths, from the last rehearsal run on this screen: text.
	rowConflict
)

// row is one screen line: an advisory, one of its fix PRs (pr >= 0), or a
// heading line.
type row struct {
	text string
	adv  model.Advisory
	pr   int
	// pos is the advisory's 1-based place in the release set; 0 outside it.
	pos  int
	kind rowKind
}

func (r row) selectable() bool { return r.kind == rowAdvisory || r.kind == rowPR }

// New returns the screen.
func New(d Deps) Model {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Refresh == 0 {
		d.Refresh = 5 * time.Minute
	}
	return Model{deps: d, selPR: -1, maxRuns: max(0, d.MaxRuns)}
}

// Init starts the first fetch and the refresh ticker, and asks the terminal
// for its background, which the tints are shades of.
func (m Model) Init() tea.Cmd { return tea.Batch(m.fetch(), m.tick(), tea.RequestBackgroundColor) }

// runTick redraws the push box's clock each second while the start begun at
// since runs. A tick for an earlier start stops, so only one ticks at a time.
func (m Model) runTick() tea.Cmd {
	since := m.runningSince
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return runTickMsg{since: since} })
}

// errStopped is a start's error once esc has cancelled it.
var errStopped = errors.New("stopped from the screen")

func (m Model) tick() tea.Cmd {
	return tea.Tick(m.deps.Refresh, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) fetch() tea.Cmd {
	d := m.deps
	return func() tea.Msg {
		ctx := context.Background()
		s, err := state.Load(d.StatePath)
		if err != nil {
			return snapMsg{snap: source.Snapshot{Err: err}}
		}
		snap := d.Fetch(ctx, s.Bases)
		countedAt := d.Now()
		n, err := d.InFlight(ctx)
		if err != nil && snap.Err == nil {
			snap = source.Snapshot{Err: err}
		}
		return snapMsg{snap: snap, inFlight: n, countedAt: countedAt}
	}
}

// Update handles keys, fetch results and finished starts.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return m.key(msg)
	case snapMsg:
		return m.snapped(msg)
	case tea.WindowSizeMsg, tea.BackgroundColorMsg:
		return m.terminal(msg), nil
	case runTickMsg:
		if m.running != "" && msg.since.Equal(m.runningSince) {
			return m, m.runTick()
		}
		return m, nil
	case runDoneMsg:
		return m.runDone(msg)
	case rehearseDoneMsg:
		return m.rehearseDone(msg), nil
	case noteMsg:
		m.note(string(msg))
		return m, nil
	case tickMsg:
		return m, tea.Batch(m.fetch(), m.tick())
	case retryMsg:
		m.retrying = false
		return m, m.fetch()
	}
	return m, nil
}

// note puts s on the status line, in place of what was there.
// snapped takes a fetch's result: on an error it keeps the last snapshot and
// tries again soon; otherwise it shows the new one and acts on it.
func (m Model) snapped(msg snapMsg) (Model, tea.Cmd) {
	if msg.snap.Err != nil {
		m.err = fmt.Sprintf("%v (trying again in %s)", msg.snap.Err, fetchRetry)
		if m.retrying {
			return m, nil
		}
		m.retrying = true
		return m, tea.Tick(fetchRetry, func(time.Time) tea.Msg { return retryMsg{} })
	}
	m.err = ""
	m.snap, m.mirrorInFlight, m.countedAt = msg.snap, msg.inFlight, msg.countedAt
	if _, ok := m.advisory(m.listID); m.listID != "" && !ok {
		m.note(m.listID + " is no longer a draft")
		m.listID, m.confirmCVE = "", false
	}
	next, cmd := m.afterRefresh()
	if sel, ok := next.selected(); next.selID == "" && ok {
		next.selID, next.selPR = sel.adv.ID, sel.pr
	}
	return next, cmd
}

// terminal notes what the terminal says of itself: its size, and its
// background.
func (m Model) terminal(msg tea.Msg) Model {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.BackgroundColorMsg:
		m.bg, m.lightBg = msg.Color, !msg.IsDark()
	}
	return m
}

func (m *Model) note(s string) { m.status = s }

func (m *Model) updateState(fn func(*state.State) error) bool {
	if err := state.Update(m.deps.StatePath, fn); err != nil {
		m.err = err.Error()
		return false
	}
	return true
}

func (m Model) loadState() *state.State {
	s, err := state.Load(m.deps.StatePath)
	if err != nil {
		return state.Empty() // the error shows on the next state update
	}
	return s
}

// afterRefresh runs on every fresh snapshot: it drops vanished work and set
// entries, reports advisories whose runs are all done, and starts whatever the
// cap allows. It's the only place starts happen, so they always use a fresh
// in-flight count. A snapshot with an error never gets here, so a failed fetch
// never shrinks the set.
func (m Model) afterRefresh() (Model, tea.Cmd) {
	var notes []string
	var toReport []string
	now := m.deps.Now()
	m.updateState(func(s *state.State) error {
		notes = queue.Reconcile(s, m.snap.Advisories, now)
		for _, id := range releaseset.Prune(s, m.snap.Advisories) {
			notes = append(notes, id+" left the release set: no longer a draft")
		}
		for _, e := range queue.Finished(s) {
			switch {
			case e.GHSA == m.running:
			case len(e.Started) == 0:
				queue.Unmark(s, e.GHSA)
				notes = append(notes, e.GHSA+": nothing started, so nothing to report")
			default:
				toReport = append(toReport, e.GHSA)
			}
		}
		return nil
	})
	if len(notes) > 0 {
		m.note(strings.Join(notes, " · "))
	}
	cmds := make([]tea.Cmd, 0, len(toReport)+1)
	for _, id := range toReport {
		cmds = append(cmds, m.report(id, true))
	}
	cmds = append(cmds, m.schedule())
	return m, tea.Batch(cmds...)
}

// report posts an advisory's CI-status comment, then unmarks it. The network
// call runs on a copy of the state, outside the state lock.
// report posts id's CI results on the advisory. unmark drops it from the queue
// afterwards, for a queued advisory whose runs have all finished.
func (m Model) report(id string, unmark bool) tea.Cmd {
	a, ok := m.advisory(id)
	if !ok {
		return nil
	}
	a.PRs = slices.Clone(a.PRs)
	failures := m.loadState().Failures[id]
	for i := range a.PRs {
		a.PRs[i].StartError = failures[a.PRs[i].Number]
	}
	d := m.deps
	return func() tea.Msg {
		local, err := state.Load(d.StatePath)
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
			err = d.Report(ctx, local, a)
			cancel()
		}
		if err == nil {
			err = state.Update(d.StatePath, func(s *state.State) error {
				if cid, ok := local.CommentIDs[id]; ok {
					s.CommentIDs[id] = cid
				}
				if unmark {
					queue.Unmark(s, id)
				}
				return nil
			})
		}
		if err != nil {
			return noteMsg(fmt.Sprintf("couldn't report %s: %v", id, err))
		}
		return noteMsg("reported CI for " + id + " on the advisory")
	}
}

// schedule starts the next advisory's PRs if a slot is free and no start is in
// progress. A PR already running on its current head is adopted; one that's
// red or cancelled on its current head and base is re-run through the API;
// the rest go through ghsa-ci.sh.
func (m *Model) schedule() tea.Cmd {
	if m.running != "" {
		return nil
	}
	starts := queue.Next(m.loadState(), m.mirrorInFlight, m.countedAt, m.maxRuns)
	if len(starts) == 0 {
		return nil
	}
	ghsa := starts[0].GHSA
	a, _ := m.advisory(ghsa)
	var adopt, rerun []flight
	var script []int
	for _, st := range starts {
		if st.GHSA != ghsa {
			continue
		}
		p, ok := prByNumber(a, st.PR)
		if !ok {
			script = append(script, st.PR)
			continue
		}
		f := flight{pr: p.Number, branch: mirror.BranchName(ghsa, p.Base, p.Number), head: p.HeadSHA, runID: p.CI.RunID}
		switch howToStart(p) {
		case adoptRun:
			f.startedAt = p.CI.StartedAt
			adopt = append(adopt, f)
		case rerunRun:
			f.base = p.CI.MergedBaseSHA
			rerun = append(rerun, f)
		case scriptRun:
			script = append(script, p.Number)
		}
	}
	d := m.deps
	run, stop := context.WithCancel(context.Background())
	m.running, m.runningSince, m.cancelRun = ghsa, d.Now(), stop
	return tea.Batch(func() tea.Msg {
		defer stop()
		return start(run, d, ghsa, adopt, rerun, script)
	}, m.runTick())
}

// start gets CI going for an advisory's PRs, off the Bubble Tea loop: it
// adopts runs already going, re-runs what it can through the API, and sends
// the rest, and any re-run that fails, through ghsa-ci.sh. Once run is
// cancelled (esc), whatever hasn't started fails with errStopped.
func start(run context.Context, d Deps, ghsa string, adopt, rerun []flight, script []int) runDoneMsg {
	done := runDoneMsg{ghsa: ghsa, startedAt: d.Now(), flights: adopt}
	for _, f := range rerun {
		var err error
		if err = run.Err(); err == nil {
			ctx, cancel := context.WithTimeout(run, callTimeout)
			err = d.Rerun(ctx, f.runID)
			cancel()
		}
		if err != nil { // e.g. too old to re-run: start it afresh instead
			script = append(script, f.pr)
			continue
		}
		f.startedAt = done.startedAt
		done.flights = append(done.flights, f)
	}
	if len(script) > 0 {
		done.prs = script
		if run.Err() == nil {
			ctx, cancel := context.WithTimeout(run, runTimeout)
			done.results, done.err = d.Run(ctx, ghsa, script)
			cancel()
		}
		if run.Err() != nil {
			done.err = errStopped
		}
	}
	return done
}

type startKind int

const (
	scriptRun startKind = iota
	adoptRun
	rerunRun
)

// howToStart decides how to get CI for a PR: adopt a run already going on its
// head, re-run a red or cancelled one that tested its head on the current base,
// or start afresh through ghsa-ci.sh.
func howToStart(p model.FixPR) startKind {
	if p.CI.RunID == 0 || p.CI.RunHeadSHA != p.HeadSHA {
		return scriptRun
	}
	switch p.CI.State {
	case model.CIRunning:
		return adoptRun
	case model.CIRed, model.CICancelled:
		if p.CI.MergedBaseSHA != "" && !p.CI.BaseMoved() {
			return rerunRun
		}
	case model.CINever, model.CIGreen, model.CIUnconfirmed:
	}
	return scriptRun
}

func prByNumber(a model.Advisory, n int) (model.FixPR, bool) {
	for _, p := range a.PRs {
		if p.Number == n {
			return p, true
		}
	}
	return model.FixPR{}, false
}

func (m Model) runDone(msg runDoneMsg) (Model, tea.Cmd) {
	m.running, m.cancelRun = "", nil
	m.updateState(func(s *state.State) error {
		for _, f := range msg.flights {
			queue.RecordFlight(s, msg.ghsa, f.pr, f.branch, f.head, f.base, f.startedAt, f.runID)
		}
		queue.RecordStart(s, msg.ghsa, msg.results, msg.startedAt)
		var rest []int
		for _, n := range msg.prs {
			if !slices.ContainsFunc(msg.results, func(r runner.Result) bool { return r.ForkPR == n }) {
				rest = append(rest, n)
			}
		}
		switch {
		case len(rest) == 0:
		case msg.err != nil:
			queue.RecordFailure(s, msg.ghsa, rest, msg.err.Error())
		default:
			queue.RecordFailure(s, msg.ghsa, rest, "ghsa-ci.sh reported no result")
		}
		return nil
	})
	if msg.err != nil {
		m.note(fmt.Sprintf("%s: %v", msg.ghsa, msg.err))
	}
	// The next start waits for a fresh in-flight count.
	return m, m.fetch()
}

// rehearseSet runs the release set's merge rehearsal off the Bubble Tea loop,
// one at a time.
func (m Model) rehearseSet() (Model, tea.Cmd) {
	if m.rehearsing {
		m.note("already rehearsing")
		return m, nil
	}
	set := m.releaseSet()
	if len(set) == 0 {
		return m, nil
	}
	m.rehearsing = true
	run := m.deps.Rehearse
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), rehearse.Timeout)
		defer cancel()
		rep, err := run(ctx, set)
		return rehearseDoneMsg{rep: rep, err: err}
	}
}

// rehearseDone records a finished rehearsal's words, and keeps its conflict
// paths for the screen. A failed rehearsal leaves the last record alone.
func (m Model) rehearseDone(msg rehearseDoneMsg) Model {
	m.rehearsing = false
	if msg.err != nil {
		m.note("couldn't rehearse the release set: " + msg.err.Error())
		return m
	}
	m.lastReport = &msg.rep
	m.updateState(func(s *state.State) error { s.Rehearsal = msg.rep.Record(); return nil })
	return m
}

func (m Model) advisory(id string) (model.Advisory, bool) {
	for _, a := range m.snap.Advisories {
		if a.ID == id {
			return a, true
		}
	}
	return model.Advisory{}, false
}

// rows are the main screen's body lines. With a release set, the set comes
// first, in order, under its heading, then the other drafts under theirs, and
// each section has its own column heading line. The other drafts follow s's
// sort; grouped by contributor, each group has a heading.
func (m Model) rows(s *state.State) []row {
	sort := releaseset.Sort(s.Sort)
	l := releaseset.Arrange(m.snap.Advisories, s.Set, sort)
	var rows []row
	if len(l.Set) > 0 {
		reh := s.Rehearsal
		rows = append(rows,
			row{kind: rowHeading, text: render.SetHeader(len(l.Set), reh, reh.Freshness(l.SetIDs(), m.snap.Advisories), reh.UpstreamMoved(m.snap.UpstreamTips), m.deps.Now())},
			row{kind: rowColumns, text: render.ColumnHeader(true)})
		for i, a := range l.Set {
			rows = appendAdvisory(rows, a, i+1, m.conflictRows(reh, a.ID))
		}
		n := 0
		for _, g := range l.Others {
			n += len(g.Advisories)
		}
		rows = append(rows, row{kind: rowHeading, text: render.OthersHeader(n)},
			row{kind: rowColumns, text: render.ColumnHeader(false)})
	}
	for _, g := range l.Others {
		if sort == releaseset.ByContributor {
			rows = append(rows, row{kind: rowHeading, text: groupHeading(g)})
		}
		for _, a := range g.Advisories {
			rows = appendAdvisory(rows, a, 0, nil)
		}
	}
	return rows
}

// appendAdvisory appends a's row, its conflict lines and its PR rows; pos is
// its set position, or 0.
func appendAdvisory(rows []row, a model.Advisory, pos int, conflicts []row) []row {
	rows = append(rows, row{adv: a, pr: -1, pos: pos})
	rows = append(rows, conflicts...)
	for i := range a.PRs {
		rows = append(rows, row{adv: a, pr: i, pos: pos, kind: rowPR})
	}
	return rows
}

// conflictRows are a set entry's conflict lines, one per branch it failed on,
// from the rehearsal run on this screen. They show only while that rehearsal
// is the recorded one: a record written elsewhere (by status) has no paths.
func (m Model) conflictRows(rec *model.Rehearsal, ghsa string) []row {
	if m.lastReport == nil || rec == nil || !m.lastReport.At.Equal(rec.At) {
		return nil
	}
	i := slices.IndexFunc(m.lastReport.Outcomes, func(o rehearse.Outcome) bool { return o.GHSA == ghsa })
	if i < 0 {
		return nil
	}
	c := m.lastReport.Outcomes[i].Conflicts
	rows := make([]row, 0, len(c))
	for _, branch := range slices.Sorted(maps.Keys(c)) {
		rows = append(rows, row{kind: rowConflict, text: branch + ": " + strings.Join(c[branch], ", ")})
	}
	return rows
}

// groupHeading is a contributor group's heading: the login, or "no PRs yet",
// and how many of their advisories are already in the set.
func groupHeading(g releaseset.Group) string {
	s := g.Contributor
	if s == "" {
		s = "no PRs yet"
	}
	if g.InSet > 0 {
		s += fmt.Sprintf("  (%d in set)", g.InSet)
	}
	return s
}

// cursor is the selected row's index, found by advisory and PR so it survives
// re-sorting. It's never a heading, unless there are only headings.
func (m Model) cursor(rows []row) int {
	for i, r := range rows {
		if r.selectable() && r.adv.ID == m.selID && r.pr == m.selPR {
			return i
		}
	}
	for i, r := range rows { // the PR row went away: fall back to its advisory
		if r.kind == rowAdvisory && r.adv.ID == m.selID {
			return i
		}
	}
	return max(0, slices.IndexFunc(rows, row.selectable))
}

func (m Model) selected() (row, bool) {
	rows := m.rows(m.loadState())
	if len(rows) == 0 {
		return row{}, false
	}
	r := rows[m.cursor(rows)]
	return r, r.selectable()
}

// moveCursor selects the advisory or PR row delta such rows away, stepping
// over headings and stopping at either end.
func (m *Model) moveCursor(delta int) {
	rows := m.rows(m.loadState())
	if len(rows) == 0 {
		return
	}
	step := 1
	if delta < 0 {
		step, delta = -1, -delta
	}
	i := m.cursor(rows)
	for ; delta > 0; delta-- {
		j := i + step
		for j >= 0 && j < len(rows) && !rows[j].selectable() {
			j += step
		}
		if j < 0 || j >= len(rows) {
			break
		}
		i = j
	}
	if rows[i].selectable() {
		m.selID, m.selPR = rows[i].adv.ID, rows[i].pr
	}
}
