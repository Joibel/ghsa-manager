# Release Set and Merge Rehearsal Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Alan picks an ordered release set of draft advisories in place on
the main screen. The set sits at the top. A merge rehearsal (`M`, or
`ghsa-manager rehearse`) merges each advisory's fix PRs in set order onto the
upstream heads in a private bare repository and reports what collides. `A`
opens a Claude session on the result.

**Architecture:** A new `internal/releaseset` package owns the set's state
operations (toggle, move, prune) and the main screen's arrangement (the set,
then the other drafts in one of three sorts). A new `internal/rehearse`
package wraps a bare git repository (fetch over HTTPS with `gh` as the
credential helper, `merge-tree`, `commit-tree`) and runs the rehearsal
algorithm. The last rehearsal's inputs and result words go in the state file
as `model.Rehearsal`. Conflict paths stay in memory and in `rehearse`'s
output. `internal/session` gains a second window kind, `release-set`.

**Tech Stack:** Go, go-github v90, cobra, Bubble Tea/lipgloss, testify, git
2.56 (`merge-tree --write-tree`), tmux, Claude Code CLI.

**Spec:** `docs/superpowers/specs/2026-12-04-release-set-design.md`. It builds
on `2026-11-26-ghsa-manager-design.md` and
`2026-11-27-release-checklist-design.md`. Read all three.

## Global Constraints

- The rehearsal fetches only from `https://github.com/<owner>/<repo>.git`.
  Every git command it runs carries
  `-c credential.helper= -c 'credential.helper=!gh auth git-credential'`
  (the empty value clears any inherited helpers), `-c core.hooksPath=/dev/null`
  and the env `GIT_TERMINAL_PROMPT=0`. The helper is never written to any git
  config file. The tool never reads or handles the token for git.
- Nothing the rehearsal makes is ever pushed. It never touches the security
  checkout (`cfg.Checkout`).
- The rehearsal repository is `$XDG_STATE_HOME/ghsa-manager/rehearsal/<owner>_<repo>.git`
  (default `~/.local/state/…`). Every directory the tool creates on that path
  is `0700`.
- The state file gains only GHSA IDs, the sort name, SHAs, a time and result
  words. Conflict paths are never written to the state file or logged.
- The result words, exactly: `clean`, `collides with N` (N is a 1-based set
  position), `conflicts with <branch>`, `nothing to merge`.
- Main-screen keys: `s` add/remove from the set, `J`/`K` move down/up in the
  set, `S` cycle the sort, `M` run the rehearsal, `A` open Claude on the
  rehearsal. No existing key changes.
- The release session's tmux window name and `@ghsa_key` are both
  `release-set`. Its session ID is `session.SessionID(upstream, "release-set")`.
  Claude runs with the same no-MCP flags as the advisory sessions.
- With an empty set, the main screen and `status` look exactly as they do
  today.
- `make check` passes after each task. Commits are conventional commits
  (commitlint runs).

## Review Focus

1. **A fork PR that can't be fetched** (the PR closed, or the fork was deleted
   since the last fetch) fails the whole rehearsal with an error naming the
   GHSA and PR number. The previous rehearsal record stays as it was.
   *(Task 4 test)*
2. **A fix PR whose base branch doesn't exist upstream** fails the rehearsal
   with an error naming the branch. It must not record a misleading `clean`.
   *(Task 4 test)*
3. **A failed fetch never shrinks the set.** Pruning happens only on a snapshot
   with no error. An advisory missing from a failed fetch keeps its place.
   *(Task 6 test)*
4. **An old state file** with no `set`, `sort` or `rehearsal` keys loads, and
   the screen and `status` output are byte-for-byte what they are today.
   *(Task 2 and Task 5 tests)*
5. **Two rehearsals at once** (the TUI's `M` and the Claude session's
   `rehearse`) are serialised by a lock on the repository, not interleaved.
   *(Task 3 test)*

---

### Task 1: PR creation times and upstream branch heads

**Files:**
- Modify: `internal/model/model.go` (`FixPR.CreatedAt`)
- Modify: `internal/source/source.go` (fill it; add `Snapshot.UpstreamTips`)
- Test: `internal/source/source_test.go`

**Interfaces:**
- Produces:
  - `FixPR.CreatedAt time.Time`, from the pull request's `created_at`.
  - `Snapshot.UpstreamTips map[string]string`: for every distinct base branch
    of any fix PR, the upstream branch's head SHA. A base that's missing
    upstream (404) is left out of the map.

- [ ] **Step 1: Write failing tests.** In `fakeGitHubRefs`, give the fork PRs
  `created_at` values, and add handlers for
  `/repos/example/upstream/branches/main` and `…/branches/release-4.1`
  returning SHAs different from the mirror's `mainTip`/`relTip`.
  `TestFetchPRCreatedAt` asserts each PR's `CreatedAt`.
  `TestFetchUpstreamTips` asserts `UpstreamTips` equals
  `{"main": <upstream sha>, "release-4.1": <upstream sha>}`, which are
  not the mirror tips. A 500 on an upstream branch sets `Snapshot.Err`.
- [ ] **Step 2:** `go test ./internal/source/` fails.
- [ ] **Step 3: Implement.** Generalise `baseCache` to take the repository it
  reads (`gh.Repo`), and keep a second one for the upstream in `fetchAll`.
  `fixPR` asks both. Copy the upstream cache's non-empty tips into the
  snapshot.
- [ ] **Step 4:** `go test ./internal/source/` passes. `make check` passes.
- [ ] **Step 5:** commit `feat(source): read PR creation times and upstream branch heads`.

### Task 2: The release set and its arrangement

**Files:**
- Create: `internal/releaseset/releaseset.go`
- Test: `internal/releaseset/releaseset_test.go`
- Modify: `internal/state/state.go` (new fields); test in `internal/state/state_test.go`
- Create: `internal/model/rehearsal.go` (the record type only; its methods come in Task 5)

**Interfaces:**
- Consumes: `FixPR.CreatedAt` (Task 1).
- Produces, in `model`:
  ```go
  // Rehearsal is the last merge rehearsal's inputs and result words.
  type Rehearsal struct {
      At      time.Time         `json:"at"`
      Order   []string          `json:"order"`
      Heads   map[string]string `json:"heads"`   // HeadKey → the SHA merged
      Bases   map[string]string `json:"bases"`   // branch → the upstream SHA merged onto
      Results map[string]string `json:"results"` // GHSA → result word
  }
  func HeadKey(ghsa string, pr int) string // "GHSA-aaaa-bbbb-cccc#12"
  ```
- Produces, in `state.State`:
  `Set []string \`json:"set,omitempty"\``,
  `Sort string \`json:"sort,omitempty"\``,
  `Rehearsal *model.Rehearsal \`json:"rehearsal,omitempty"\``.
- Produces, in `releaseset`:
  ```go
  type Sort string
  const (ByAdvisory Sort = ""; ByPRAge Sort = "pr-age"; ByContributor Sort = "contributor")
  func NextSort(s Sort) Sort // ByAdvisory → ByPRAge → ByContributor → ByAdvisory; unknown → ByAdvisory
  func Toggle(s *state.State, id string) (added bool) // appends at the bottom, or removes
  func Move(s *state.State, id string, delta int) bool // false when id isn't in the set; clamps at the ends
  func Prune(s *state.State, advs []model.Advisory) []string // drops set IDs not in advs; returns them
  func Contributor(a model.Advisory) string // author of the oldest fix PR by CreatedAt; "" with no PRs
  type Group struct { Contributor string; InSet int; Advisories []model.Advisory }
  type Layout struct { Set []model.Advisory; Others []Group }
  func Arrange(advs []model.Advisory, set []string, sort Sort) Layout
  ```

- [ ] **Step 1: Write failing tests.**
  - `state`: `TestLoadOldStateHasNoSet` loads a file with none of the new
    keys and gets a nil `Set`, `""` `Sort` and nil `Rehearsal`. A round trip
    keeps all three.
  - `releaseset`:
    - `TestToggle`: adding A then B gives `[A B]`. Toggling A again gives `[B]`
      and returns false.
    - `TestMove`: in `[A B C]`, `Move(C, -1)` gives `[A C B]`, `Move(A, -5)`
      is a no-op that returns true, and `Move(X, 1)` returns false.
    - `TestPrune`: with set `[A B]` and advisories `[A]`, the set becomes `[A]`
      and the call returns `[B]`.
    - `TestArrange`:
      - Set advisories come out in set order. A set ID missing from `advs` is
        skipped. Set advisories never appear in `Others`.
      - `ByAdvisory`: one group, `Contributor ""`, in `advs` order.
      - `ByPRAge`: oldest fix PR first, ties in `advs` order, and advisories
        with no PRs last.
      - `ByContributor`: groups are ordered by each contributor's oldest PR,
        with the oldest PR first within a group. The no-PRs group (`""`)
        comes last. `InSet` counts set advisories with that contributor.
    - `TestContributor`: with PRs by `bob` (newer) and `ann` (older), it
      returns `ann`.
- [ ] **Step 2:** `go test ./internal/releaseset/ ./internal/state/` fails.
- [ ] **Step 3: Implement.** Use `slices.SortStableFunc` everywhere, so ties
  keep `advs` order. `HeadKey` is `fmt.Sprintf("%s#%d", ghsa, pr)`.
- [ ] **Step 4:** both packages pass. `make check` passes.
- [ ] **Step 5:** commit `feat(releaseset): an ordered release set and the screen's arrangement`.

### Task 3: The rehearsal's git repository

**Files:**
- Create: `internal/rehearse/repo.go`
- Test: `internal/rehearse/repo_test.go`, plus `internal/rehearse/fixture_test.go`
  (shared test helper)
- Modify: `internal/state/state.go` (export the state directory)

**Interfaces:**
- Produces, in `state`: `func Dir() string`, the `$XDG_STATE_HOME/ghsa-manager`
  directory that `Path` already uses. `Path` uses it.
- Produces, in `rehearse`:
  ```go
  func RepoDir(upstream string) string // filepath.Join(state.Dir(), "rehearsal", <owner>_<repo>+".git")
  type Repo struct {
      Dir string
      // URL maps "owner/repo" to a fetch URL. Open sets https://github.com/<repo>.git;
      // tests swap in local paths.
      URL func(repo string) string
  }
  func Open(ctx context.Context, dir string) (*Repo, error)    // MkdirAll 0700 + chmod 0700 up to dir; `git init --bare` if dir has no HEAD
  func (r *Repo) Lock() (unlock func() error, err error)        // exclusive flock on dir+".lock", blocking
  func (r *Repo) Fetch(ctx context.Context, repo string, refspecs ...string) error
  func (r *Repo) RevParse(ctx context.Context, ref string) (string, error)
  // MergeTree is a three-way merge of theirs into ours with no working tree.
  // conflicts is nil when it's clean; otherwise it lists the conflicted paths.
  func (r *Repo) MergeTree(ctx context.Context, ours, theirs string) (tree string, conflicts []string, err error)
  func (r *Repo) CommitTree(ctx context.Context, tree string, parents ...string) (string, error)
  ```
- Test helper, in `fixture_test.go` (used again in Task 4):
  `func newFixture(t *testing.T) *fixture` builds, under `t.TempDir()`, an
  upstream repo with `main` and `release-4.0` branches. `fixture` has
  `commit(repo, branch string, files map[string]string) string`,
  `forkPR(fork string, pr int, base string, files map[string]string) string`
  (it makes a commit on top of base's current upstream head in a repo named
  `fork` and sets `refs/pull/<pr>/head` there with `git update-ref`), and
  `url(repo string) string` mapping names to local paths. The commits use a
  fixed author and committer via `GIT_*` env.

- [ ] **Step 1: Write failing tests.**
  - `TestOpenCreatesPrivateBareRepo`: `Open` on a new nested path creates a
    bare repository, and every created directory is `0700`. A second `Open`
    reuses the repository.
  - `TestFetchAndMerge`: fetch upstream `main` and a fork PR into
    `refs/upstream/main` and `refs/ghsa/G/1`. `MergeTree` of two PRs touching
    different files is clean (nil conflicts). `CommitTree` with both parents
    gives a commit whose tree is that tree. Two PRs that change the same line
    of `a.go` give `conflicts == ["a.go"]` and no error.
  - `TestNoCredentialHelperWritten`: after a fetch,
    `git config --file <dir>/config --get-all credential.helper` prints
    nothing.
  - `TestGitArgs`: the unexported command builder, given `fetch x`, yields
    args containing, in order, `-c credential.helper=`,
    `-c credential.helper=!gh auth git-credential`,
    `-c core.hooksPath=/dev/null`, and an env containing
    `GIT_TERMINAL_PROMPT=0`.
  - `TestLockSerialises`: a second `Lock` blocks until the first unlock (use a
    channel with a short timeout to show it hasn't returned yet).
- [ ] **Step 2:** `go test ./internal/rehearse/` fails.
- [ ] **Step 3: Implement.** One unexported
  `func (r *Repo) git(ctx context.Context, args ...string) *exec.Cmd` builds
  every command: `git -C <dir>` plus the Global Constraints' `-c` flags plus
  `-c user.name=ghsa-manager -c user.email=ghsa-manager@localhost.invalid`, and
  the env `GIT_TERMINAL_PROMPT=0` on top of `os.Environ()`. `MergeTree` runs
  `merge-tree --write-tree --name-only --no-messages ours theirs`. Exit 0 is
  clean, exit 1 is a conflict (the first stdout line is the tree, the rest are
  paths), and anything else is an error carrying stderr. `CommitTree` uses
  `-m "rehearsal"`. `Lock` uses `unix.Flock` like `state.lock`.
- [ ] **Step 4:** `go test ./internal/rehearse/` passes. `make check` passes.
- [ ] **Step 5:** commit `feat(rehearse): a private bare repository for merge rehearsals`.

### Task 4: The rehearsal

**Files:**
- Create: `internal/rehearse/rehearse.go`
- Test: `internal/rehearse/rehearse_test.go`

**Interfaces:**
- Consumes: `Repo` and the fixture (Task 3), `model.Rehearsal` and
  `model.HeadKey` (Task 2).
- Produces:
  ```go
  type PR struct { Number int; Base string }
  type Entry struct { GHSA, Fork string; PRs []PR }
  func Entries(set []model.Advisory) []Entry // keeps order and each advisory's PR order

  type Kind int
  const (Clean Kind = iota; Collides; Conflicts; NothingToMerge)
  type Outcome struct {
      GHSA      string
      Kind      Kind
      With      int                 // Collides: the 1-based set position collided with
      Branch    string              // Conflicts: the branch it doesn't merge into on its own
      Conflicts map[string][]string // branch → conflicted paths; nil when Clean
  }
  func (o Outcome) Word() string // the Global Constraints' words

  type Report struct {
      At       time.Time
      Outcomes []Outcome          // one per entry, in set order
      Heads    map[string]string  // model.HeadKey → the fetched SHA
      Bases    map[string]string  // branch → the upstream SHA started from
  }
  func (rep Report) Record() *model.Rehearsal
  func Run(ctx context.Context, r *Repo, upstream string, set []Entry, now time.Time) (Report, error)
  ```

- [ ] **Step 1: Write failing tests** with the fixture (all in one test file,
  table-free, one scenario per test):
  - `TestRehearseClean`: two entries touching different files are `clean`,
    `clean`. `Heads` and `Bases` hold the fetched SHAs.
  - `TestRehearseCollides`: entries 1 and 2 both change line 1 of `a.go` on
    `main`. The outcomes are `clean` and `collides with 1`, and entry 2's
    `Conflicts` is `{"main": ["a.go"]}`.
  - `TestRehearseCollidesWithEarliestBreaker`: entry 3 merges cleanly onto
    upstream + #1 but not onto upstream + #1 + #2, so it's `collides with 2`.
  - `TestRehearseCollidesOnlyTogether`: entry 3 merges cleanly with #1 alone
    and with #2 alone, but not on top of both. It reports `collides with 2`.
  - `TestRehearseConflictsWithUpstream`: a PR based on an old commit that
    conflicts with a newer upstream commit is `conflicts with main`. That wins
    over a collision on another branch of the same advisory.
  - `TestRehearseDropsWholeAdvisory`: entry 1 has PRs on `main` (clean) and
    `release-4.0` (conflicts with upstream). Entry 2 changes the same line on
    `main` as entry 1's main PR and is still `clean`, because entry 1 dropped
    on every branch.
  - `TestRehearseNothingToMerge`: an entry with no PRs is `nothing to merge`
    and still counts as a position: the next entry's collision names
    positions correctly.
  - `TestRehearseUnfetchablePR` (Review Focus #1): a PR number with no
    `refs/pull/N/head` returns an error that contains the GHSA and `#N`.
  - `TestRehearseMissingBase` (Review Focus #2): a PR whose base doesn't exist
    upstream returns an error containing the branch name.
  - `TestRecord`: `Record()` copies `At`, `Heads` and `Bases`, sets `Order` to
    the outcomes' GHSAs, and maps each GHSA to `Word()`.
- [ ] **Step 2:** `go test ./internal/rehearse/` fails.
- [ ] **Step 3: Implement `Run`.** Take `r.Lock()` for the whole run. Fetch
  each distinct base from `upstream` into `refs/upstream/<b>` (one fetch per
  base, so a missing one names itself), then each entry's PRs from its fork
  into `refs/ghsa/<GHSA>/<n>` (one fetch per fork). `RevParse` each ref into
  `Bases` and `Heads`. Then:

  ```
  tips := copy of Bases                   // branch → current tip
  after := []map[string]string{}          // tips after each clean entry, with its position
  for i, e := range set:
      if no PRs: NothingToMerge; continue
      next := copy(tips); failed := nil
      for each PR p: merge p onto next[p.Base]; clean → next[p.Base] = CommitTree(tree, next[p.Base], head)
                                            else  → failed += (p, conflicts)
      if failed is empty: tips = next; after += (position i+1, copy(tips)); Clean; continue
      for each failed p:
          if MergeTree(Bases[p.Base], head) conflicts → candidate Conflicts(p.Base)
          else: walk `after` in order; the first snapshot where MergeTree(snap[p.Base], head)
                conflicts gives candidate Collides(its position)
                (none found → treat as Conflicts(p.Base))
      outcome = the first Conflicts candidate in PR order, else the Collides with the smallest position
      Conflicts map = each failed PR's base → its paths from the in-sequence merge
  ```
- [ ] **Step 4:** `go test ./internal/rehearse/` passes. `make check` passes.
- [ ] **Step 5:** commit `feat(rehearse): merge the release set in order and report collisions`.

### Task 5: Freshness, shared cell texts and `status`

**Files:**
- Modify: `internal/model/rehearsal.go` (methods); test in `internal/model/rehearsal_test.go`
- Modify: `internal/render/text.go` (cell texts), `internal/render/plain.go`
- Test: `internal/render/plain_test.go`
- Modify: `cmd/status.go`

**Interfaces:**
- Consumes: `Rehearsal`, `HeadKey` (Task 2); `releaseset.Arrange` (Task 2);
  `Snapshot.UpstreamTips` (Task 1).
- Produces, in `model`:
  ```go
  type Freshness int
  const (NotRun Freshness = iota; Current; OutOfDate)
  // Freshness: NotRun for a nil record; OutOfDate when Order != set, or the
  // set's current PRs (by HeadKey and HeadSHA, from advs) differ in any way
  // from Heads, including a PR added or gone; else Current.
  func (r *Rehearsal) Freshness(set []string, advs []Advisory) Freshness
  // UpstreamMoved: some recorded base has a known tip in tips that differs.
  func (r *Rehearsal) UpstreamMoved(tips map[string]string) bool
  ```
- Produces, in `render`:
  ```go
  func MergeText(r *model.Rehearsal, ghsa string) string // its result word, or "–"
  // "RELEASE SET · 3 picked · rehearsal 11:42 (current)", "(out of date)",
  // or "RELEASE SET · 3 picked · rehearsal not run"; + " · upstream moved" when moved.
  func SetHeader(n int, r *model.Rehearsal, f model.Freshness, moved bool) string
  func OthersHeader(n int) string // "OTHER DRAFTS · 23"
  // Plain gains the set and the rehearsal record.
  func Plain(w io.Writer, snap source.Snapshot, queue []string, lists map[string]model.Checklist,
      set []string, reh *model.Rehearsal) error
  ```

- [ ] **Step 1: Write failing tests.**
  - `TestFreshness`: nil → `NotRun`. A matching record → `Current`. A
    reordered set → `OutOfDate`. A changed head SHA → `OutOfDate`. A PR added
    to a set advisory → `OutOfDate`. An upstream move alone stays `Current`.
  - `TestUpstreamMoved`: true only when a recorded base's tip is known and
    different. An unknown tip isn't a move.
  - `TestSetHeader`: the exact strings above, with `At` formatted `15:04`.
  - `TestPlain` keeps passing unchanged with `nil, nil` (Review Focus #4).
    `TestPlainReleaseSet`: with set `[D A]` and a record, the output starts
    with the `SetHeader` line, then D's and A's rows with their position,
    their PR rows and a MERGE cell, then `OthersHeader`, then the rest in
    advisory order.
- [ ] **Step 2:** `go test ./internal/model/ ./internal/render/` fails.
- [ ] **Step 3: Implement.** A set row is today's advisory row with the set
  position before it and the MERGE cell after REL. Pick the widths to match
  the TUI in Task 7. `status` passes `st.Set` and `st.Rehearsal`. It never
  runs git.
- [ ] **Step 4:** tests pass. `make check` passes.
- [ ] **Step 5:** commit `feat(render): show the release set and its rehearsal in status`.

### Task 6: The set on the main screen

**Files:**
- Modify: `internal/tui/model.go` (rows, cursor, pruning), `internal/tui/keys.go`
  (`s`, `J`, `K`, `S`, help), `internal/tui/view.go` (headers and set rows)
- Test: `internal/tui/model_test.go`, `internal/tui/view_test.go`

**Interfaces:**
- Consumes: `releaseset.*` (Task 2), `render.SetHeader`/`OthersHeader`/`MergeText`
  and `model.Freshness` (Task 5).
- Produces: `row` gains a kind: an advisory, a PR, or a non-selectable line
  (the set header, the others header, a contributor group header, and in
  Task 7 a conflict line). `rows(s *state.State) []row` builds them from
  `releaseset.Arrange(m.snap.Advisories, s.Set, releaseset.Sort(s.Sort))`.
  Header rows appear only when the set is non-empty, except the group
  headers, which appear whenever the sort is `ByContributor`. A group header
  reads `<login>` (or `no PRs yet`), plus `  (n in set)` when `InSet > 0`.

- [ ] **Step 1: Write failing tests** (the existing fake `Deps` and state in
  a temp dir):
  - `TestToggleSet`: `s` on idA's PR row adds idA. The set header and the
    others header appear, idA moves to the top, and the cursor is still on
    the same PR row. `s` again removes it, and the screen matches today's.
  - `TestMoveInSet`: with set `[A D]`, `J` on A gives `[D A]`, `K` on A gives
    `[A D]`. `J` on an advisory outside the set notes "not in the release set".
  - `TestSortCycles`: `S` three times goes pr-age, contributor, back to
    default. It's saved in the state file, and a new `Model` reads it back.
  - `TestCursorSkipsHeaders`: `j`/`k` never land on a header row.
  - `TestPruneOnlyOnGoodFetch` (Review Focus #3): with set `[A D]`, a snapshot
    without D prunes D and notes "GHSA-dddd-eeee-ffff left the release set: no
    longer a draft". A snapshot with `Err` set leaves the set alone.
  - `TestEmptySetLooksLikeToday` (Review Focus #4): with an empty set,
    `View()` has no `RELEASE SET` or `OTHER DRAFTS` line, and its lines
    equal those from the same snapshot rendered at the commit before this
    task. Capture them into the test as literal strings before you change
    the view.
- [ ] **Step 2:** `go test ./internal/tui/` fails.
- [ ] **Step 3: Implement.** Prune inside `afterRefresh`'s existing
  `updateState` (it only runs on a good snapshot). `moveCursor` steps over
  non-selectable rows. `cursor`/`selected` keep finding rows by `selID`/`selPR`.
  Add `s add/remove from set · J/K move in set · S sort` to `help`.
- [ ] **Step 4:** `go test ./internal/tui/` passes. `make check` passes.
- [ ] **Step 5:** commit `feat(tui): pick and order a release set in place`.

### Task 7: Rehearsing from the screen

**Files:**
- Modify: `internal/tui/model.go` (`Deps.Rehearse`, the run and its done message),
  `internal/tui/keys.go` (`M`), `internal/tui/view.go` (MERGE, conflict lines, footer)
- Modify: `cmd/root.go` (wire `Rehearse`)
- Test: `internal/tui/model_test.go`, `internal/tui/view_test.go`

**Interfaces:**
- Consumes: `rehearse.Entries`, `rehearse.Open`, `rehearse.RepoDir`,
  `rehearse.Run`, `Report.Record` (Tasks 3–4).
- Produces:
  - `Deps.Rehearse func(ctx context.Context, set []model.Advisory) (rehearse.Report, error)`.
  - In `cmd`: `func rehearseSet(ctx context.Context, upstream gh.Repo, set []model.Advisory) (rehearse.Report, error)`,
    which runs `Open(ctx, RepoDir(upstream.String()))` and then
    `Run(ctx, repo, upstream.String(), Entries(set), time.Now())`. Task 8
    reuses it.
  - `Model` keeps `rehearsing bool` and `report *rehearse.Report` (the last
    run's full outcomes, in memory only).

- [ ] **Step 1: Write failing tests** with a fake `Rehearse`:
  - `TestRehearseKey`: `M` with a set calls `Rehearse` with the set's
    advisories in order, and the footer shows `rehearsing…` until it's done.
    When it's done, `state.Rehearsal` equals `rep.Record()`. A second `M`
    while it runs notes "already rehearsing". `M` with an empty set notes
    "the release set is empty".
  - `TestRehearseFails`: an error goes to the notes, and the previous
    `state.Rehearsal` is unchanged.
  - `TestMergeColumn`: set rows show `render.MergeText`. Under a failed entry
    there's one dim, non-selectable line per branch, `<branch>: a.go, b.go`,
    but only while `m.report.At` equals `state.Rehearsal.At`. (A record
    written by the CLI shows the words without the paths.)
  - `TestSetHeaderFreshness`: the set header shows `out of date` after a PR's
    head changes in the next snapshot, and `upstream moved` after
    `UpstreamTips` changes.
- [ ] **Step 2:** `go test ./internal/tui/` fails.
- [ ] **Step 3: Implement.** Run the rehearsal off the Bubble Tea loop, as
  `schedule` does, with a 15-minute timeout. Save the record with
  `updateState` when it's done. Add `M rehearse merge` to `help`. Wire
  `Rehearse` in `deps()` through `rehearseSet`.
- [ ] **Step 4:** `go test ./internal/tui/` passes. `make check` passes.
- [ ] **Step 5:** commit `feat(tui): rehearse the release set's merge`.

### Task 8: `rehearse`, the release session, and docs

**Files:**
- Create: `cmd/rehearse.go`
- Create: `internal/rehearse/print.go`; test in `internal/rehearse/print_test.go`
- Modify: `internal/session/session.go`; test in `internal/session/session_test.go`
- Modify: `internal/tui/model.go`, `internal/tui/keys.go` (`A`), `cmd/root.go`
- Modify: `README.md`, `CLAUDE.md`

**Interfaces:**
- Consumes: `rehearseSet` (Task 7), `releaseset.Arrange` (Task 2).
- Produces:
  - `func Print(w io.Writer, rep Report) error` in `rehearse`. It writes one
    line per outcome, ` <pos>  <GHSA>  <word>`, and under a failed one,
    `      <branch>: <path>, <path>` per branch in base order.
  - `func NewRehearseCmd(upstream, mirrorRepo *string) *cobra.Command`
    (`ghsa-manager rehearse`). It fetches a snapshot, takes the set's
    advisories from `releaseset.Arrange`, runs `rehearseSet`, saves
    `rep.Record()` into the state with `state.Update`, and calls `Print`. An
    empty set prints `the release set is empty` and exits 0. Collisions exit
    0. A failed fetch or rehearsal exits non-zero and records nothing.
  - In `session`: `const ReleaseKey = "release-set"`,
    `func (o *Opener) OpenRelease(ctx context.Context, set []model.Advisory) (string, error)`
    and `func ReleasePrompt(o *Opener, set []model.Advisory) string`. Move
    `Open`'s find/switch/new-window/set-option steps into one unexported
    helper that both call, with the key (window name and `@ghsa_key`) and
    the prompt as parameters.
  - `Deps.OpenReleaseSession func(ctx context.Context, set []model.Advisory) (string, error)`.
    `A` calls it with the set's advisories. An empty set notes "the release
    set is empty".

- [ ] **Step 1: Write failing tests.**
  - `TestPrint`: the exact lines for one clean and one colliding outcome with
    paths on two branches.
  - `TestOpenReleaseStarts`, `TestOpenReleaseSwitches`: mirror `TestOpenStarts`
    and `TestOpenSwitches`, with `-n release-set`, `@ghsa_key release-set`,
    the no-MCP flags and the session ID `SessionID(up, "release-set")`.
  - `TestReleasePrompt`: lists each set entry as `<pos>. <GHSA> <url>`, with
    the fork and fix PR links. It names
    `<self> rehearse --upstream <up> --mirror <mirror>` and
    `<self> status --upstream <up> --mirror <mirror>`. It includes the
    advisory sessions' rules, plus "Don't push to any fork's PR branch without
    Alan's say-so in this chat."
  - `TestReleasePromptKeepsDetailsOut`: no summary or description text
    appears (mirror `TestPromptKeepsDetailsOut`).
  - `TestReleaseSessionKey` (tui): `A` calls `OpenReleaseSession` with the set
    in order and puts its note in the footer.
- [ ] **Step 2:** `go test ./internal/rehearse/ ./internal/session/ ./internal/tui/` fails.
- [ ] **Step 3: Implement.** `ReleasePrompt` says the set is the advisories
  Alan plans to merge in the next release, in merge order. It says the set
  may have changed since the session started, so `status` shows the current
  one. It asks the session to run the rehearsal first and then ask Alan which
  collision to look at. Register `NewRehearseCmd` in `NewRootCmd`, and wire
  `OpenReleaseSession` in `deps()` with the same `claude`-on-PATH check as
  `openSession`.
- [ ] **Step 4: Docs.**
  - `README.md`: the release set, the new keys, `ghsa-manager rehearse`, and
    that the rehearsal fetches fork code over HTTPS using `gh` as git's
    credential helper into a private repository under the state directory.
  - `CLAUDE.md`'s security rules gain one line: "The merge rehearsal fetches
    from github.com over HTTPS with `gh auth git-credential` as git's
    credential helper, passed per command; never write it to a git config."
- [ ] **Step 5:** all tests pass. `make check` passes. `make build`, then
  check by hand in tmux, with a real set of two advisories:
  - press `M` and check the MERGE column;
  - press `A` and check that a `release-set` window opens, and that `/mcp`
    in it lists no servers;
  - check that `~/.local/state/ghsa-manager/rehearsal/` is `0700`, and that
    `git -C ~/sources/argo-workflows-security status` shows nothing new.
- [ ] **Step 6:** commit `feat: a rehearse command and a Claude session for the release set`.
