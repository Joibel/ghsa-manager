# ghsa-manager

A terminal UI for working through a repository's **draft GitHub security
advisories**. For every draft advisory, it shows:

- its temporary private fork, if it has one, or for a low advisory its public
  fix PRs (see "Low advisories, in public");
- the open fix PRs and the branches they target;
- each PR's latest CI run in a private mirror (temporary private forks can't
  run GitHub Actions), with a warning when a green run's tested base can't be
  confirmed;
- each PR's reviews, with reviews given on an earlier head marked stale.

Mark advisories for CI and ghsa-manager runs their fix PRs through the mirror's
shared `ghsa-ci.sh`, a few runs at a time. It then posts the results as one
comment on the advisory, edited in place on later runs. For CI started some
other way, `R` posts the advisory's current results without re-running them.

## Setup

ghsa-manager uses your `gh` login (`gh auth login`) and pushes to the mirror
with your SSH key. You need to be a collaborator on the advisories.

Tell it which repositories to use, in `~/.config/ghsa-manager/config.json`:

```json
{"upstream": "owner/repo", "mirror": "owner/repo-private-mirror"}
```

or with `--upstream` and `--mirror`. The mirror must provide `ghsa-ci.sh` with
`--json` support on its `mirror-sync` branch.

Two optional keys:

- `checkout`: the local clone of the security checkout, where a per-advisory
  Claude session runs. A leading `~/` is your home directory. Default:
  `~/sources/<repo name>-security`.
- `supported_branches`: how many of the upstream's newest release branches
  are supported (at least 1). Default: 2.

```json
{"upstream": "owner/repo", "mirror": "owner/repo-private-mirror",
 "checkout": "~/sources/repo-security", "supported_branches": 2}
```

## Use

```
ghsa-manager            # the TUI
ghsa-manager status     # print once and exit
ghsa-manager rehearse   # rehearse the release set's merge and print the result
```

The screen follows todaydeck's. A header names the upstream and counts the CI
runs in flight, the queue and the last fetch. The row under the cursor is
tinted, and so, more faintly, is its section: the release set, the other
drafts, or a contributor. Below the list, a status line says what last
happened, then the footer shows the keys for the selected row and the keys for
the whole screen. The arrow keys move, letters are for actions, `enter` opens
the work and `b` the browser.

A PR row says "queued for CI" while it waits its turn, and "CI started" from
when ghsa-manager starts its CI until the run finishes and gets reported. Runs
already started carry on if you unmark the advisory, and still get reported.

While ghsa-ci.sh starts an advisory's CI, a box above the status line says so,
with a clock: it pushes over SSH, so if your YubiKey is blinking, touch it.
`esc` on the main screen cancels the start. PRs it had already started carry
on; the rest show "stopped from the screen" until you mark the advisory again.

On an advisory or one of its PR rows: `enter` open the advisory's Claude
session · `b` open the advisory, or the PR on a PR row, in the browser · `c`
mark the advisory for CI (its PRs that aren't green on their head, and aren't
already running there), or, if it has PRs waiting to start, unmark those; on a
PR row, that PR alone, even if it's green (to test it on a moved base, say),
or unmark it · `t`/`B` send to the top or bottom of the queue · `x`
clear stuck runs · `R` post the current CI results now (no re-run) · `l` open
the release checklist · `p` add to or remove from the release set · `K`/`J`
move up or down in the set · `f` make a fork.

Anywhere on the main screen: `↑`/`↓` move · `tab`/`shift+tab` jump to the
next or previous section · `esc` cancel the CI start under way · `+`/`-` raise or lower the cap on
CI runs at once (from `--max-runs`, default 3; 0 pauses new starts) · `S`
cycle the sort · `M` rehearse the set's merge · `A` open the release set's
Claude session · `r` refresh · `q` quit.

On the checklist screen: `space` ticks or unticks the item under the cursor (on
a missing branch, or an item that isn't set, it waives it) · `enter` opens the
advisory's Claude session · `C` requests a CVE, after a y/n · `r` refresh ·
`esc` or `q` goes back.

The checklist wants a CVSS 4.0 score. A vector of another version shows
"not CVSS 4.0" until you tick it: ticking it says you've decided to keep it.

`enter` needs ghsa-manager running inside tmux, and `claude` on your PATH. It opens
a tmux window named after the advisory's GHSA ID, running an interactive Claude
Code session in the security checkout (`checkout` above), with no MCP servers.
Each advisory keeps one session: `enter` again switches to its window, or resumes
the session once the window is closed. The session starts knowing the
advisory's ID, links, fork, fix PRs and open checklist items, never its title
or description. It may read the advisory with `gh api`, and change it only
after you agree in the chat, scoring it with CVSS 4.0 unless you've decided
otherwise; it can request a CVE with
`ghsa-manager request-cve --upstream <upstream> --mirror <mirror> <GHSA>`
(the TUI's own repositories), and must never comment on, publish or change
the state of the advisory.

## Low advisories, in public

A low-severity advisory's fix is worked on in public: an ordinary PR on the
upstream, where the upstream's own CI runs it, not a PR in a temporary private
fork. ghsa-manager finds these PRs from links to them in the advisory's
comments, so post one once the PR is open (for example, "Fix opened as a
draft PR on main, labelled for cherry-pick to 4.0 and 4.1: <PR URL>"). The
advisory itself stays private until it's published.

- A low advisory with no linked PR shows `no public PR`. One that still has a
  fork shows `move public` and keeps showing the fork's PRs until a public PR
  is linked. From then on, only the public PRs count. `f` never makes a fork
  for a low advisory.
- Once it's fixed in public, its fork cell reads `public`. Its PRs show the
  upstream's CI, judged the same way as the mirror's. A merged PR shows
  `✓ merged` and counts as green and approved. A PR closed without merging is
  left out.
- Upstream CI runs on every push, so `c`, `t`/`B`, `x` and `R` don't act on
  these advisories, and their runs don't count against the cap.
- A `cherry-pick/X.Y` label on a public PR covers `release-X.Y` in the
  checklist's branches item.
- The rehearsal fetches open public PRs from the upstream. Merged ones are
  already there.
- The advisory's Claude session may push a branch to your own fork and open a
  draft PR, labelled for cherry-pick, after you agree in the chat. The PR and
  its commits describe a plain bug fix: never the GHSA ID, the reporter, the
  proof of concept or a link to the advisory. The session never comments on
  the advisory, so it gives you the linking comment to post.

## The release set

The release set is the advisories you plan to merge in the next release, in
merge order. `p` adds the advisory under the cursor to the end of the set or
takes it out, and `J`/`K` move it down or up. The set shows first, under its
own heading, and the other drafts follow in the order `S` picks: by advisory,
by the age of their oldest fix PR, or grouped by contributor. `status` prints
the set the same way. Advisories that are no longer drafts leave the set after
a successful refresh.

`M` rehearses the set's merge: it merges each advisory's fix PRs, in set order,
onto the upstream branches they target, and shows each one's result in the
MERGE column: `clean`, `collides with N` (it merges on its own but not after
the set's Nth entry), `conflicts with <branch>` (it doesn't merge into that
upstream branch even on its own) or `nothing to merge`. Under a failed entry,
the screen lists the conflicting paths per branch. `ghsa-manager rehearse` does
the same from the command line and prints the result with the paths. It exits
non-zero only when the rehearsal couldn't run, not when it finds collisions.
The first rehearsal fetches upstream's whole history and can take several
minutes, so run `rehearse` with a long timeout (or press `M` first).

The rehearsal never pushes anything and never touches the security checkout.
It fetches upstream's branches and the forks' PR heads from github.com over
HTTPS, with `gh` as git's credential helper (`gh auth git-credential`, passed
on each git command, never written to a git config), into a private bare
repository under the state directory
(`~/.local/state/ghsa-manager/rehearsal/`, mode `0700`). The state file keeps
only the result words and the SHAs merged; the conflicting paths are shown on
the screen and in `rehearse`'s output only.

`A` opens a Claude session about the release set, the same way `enter` does for an
advisory: a tmux window named `release-set`, in the security checkout, with no
MCP servers. It starts knowing the set in order, by GHSA ID, links, forks and
fix PRs, never titles or descriptions. It runs `ghsa-manager rehearse` for the
current result, follows the advisory sessions' rules, and doesn't push to a
fork's PR branch without your say-so in the chat.

## Development

Use the nix dev shell (direnv, or `nix develop`), run `lefthook install` once,
then `make check`. The design and plan are in `docs/superpowers/`.
