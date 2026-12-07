# The release set and a merge rehearsal: design

## Why

The list of drafts has grown too long to manage from memory. In earlier
releases Alan picked the advisories by hand. There were only a few, he had
done most of the work himself, and someone else reviewed it. That no longer
scales: he's juggling too much to know which drafts are close. *(Alan)*

He wants to pick a handful of advisories, put them in order, and get that set
over the line for the next release. Ten achievable advisories in a release
beat three severe ones. Achievable matters more than severity. *(Alan)* He also
wants to reward individual contributors, for example by picking one advisory
from each contributor. The age of the PR and the contributor are the factors
he cares about most. He's happy to do the picking himself, with the tool's
help. *(Alan)*

The order of the set is the order he works through it, and also the order he
merges in. If two fixes collide, the higher one wins: if #9 collides with #2,
#9 waits for the next release. The same applies when #9 simply isn't ready at
the last minute. *(Alan)* Before merging for real, he wants a practice run of
the merge, so collisions show up early. *(Alan)*

The real merge is one click per advisory. Clicking release on a GHSA merges
all of its fix PRs at once. *(Alan)*

This builds on `2026-11-26-ghsa-manager-design.md` and
`2026-11-27-release-checklist-design.md`. Everything in those still applies
unless this document changes it.

## Background the builder needs

- The main screen lists advisories oldest first (`Advisory.CreatedAt`), each
  followed by one row per fix PR. Existing keys on the main screen: `c u t b x
  R l a enter o p f r q`, plus `j`/`k` and the arrow keys.
- `FixPR` has `Author`, `Base` and `HeadSHA`, but no creation time. The PR's
  `created_at` is in the pull request object the source already fetches.
- The source looks up the head SHA of each **mirror** base branch
  (`baseCache.tip`), through the API. The mirror's branches lag upstream until
  `ghsa-ci.sh` fast-forwards them, so the rehearsal needs a separate lookup of
  the upstream heads.
- Each advisory's fix PRs live in its temporary private fork, at
  `github.com/<fork>`. Each PR's head is at `refs/pull/<n>/head` in the fork.
- The upstream (argo-workflows) is public.
- The security checkout (`checkout` in the config) is shared by every
  advisory's Claude session. Alan works in it too.
- git in the dev shell is 2.56. `git merge-tree --write-tree` can merge
  without a working tree.

## Goals

1. **One release set.** It's an ordered list of advisories, kept in the local
   state file. There is only one set at a time, for the next release.
   *(Alan)*
2. **The set at the top of the main screen.** The set's advisories come first,
   numbered in their order. They keep the status word, the n/6 count and the PR
   rows they have today. All other drafts follow below, under a header line.
   The set rows show nothing new about who has to act next: Alan is usually
   the bottleneck. *(Alan)*
3. **Picking in place.** *(Alan, option A)*
   - `s` on an advisory, or on one of its PR rows, adds the advisory to the
     bottom of the set. `s` on an advisory already in the set removes it.
   - `J` and `K` move the advisory under the cursor down and up within the set.
   - `S` cycles the order of the other drafts through three sorts:
     - as today (oldest advisory first);
     - oldest fix PR first;
     - grouped by contributor.
4. **A merge rehearsal, run by the tool.** *(Alan: the tool runs it, not
   Claude)* `M` runs it, in the background, as the CI queue's work does. It
   goes down the set in order and, for each advisory, merges all of its fix PRs
   into their base branches as one step. Each merge goes on top of the current
   upstream branch heads plus everything above it in the set that merged
   cleanly. Nothing is pushed anywhere.
5. **Rehearsal results on the screen.** A `MERGE` column on the set rows shows
   each advisory's result:
   - `clean`;
   - `collides with N`, where N is the set position it collides with;
   - `conflicts with <branch>`, where it doesn't merge into the upstream branch
     even on its own;
   - `nothing to merge`, for an advisory with no fix PRs.

   The set's header line shows when the rehearsal last ran, and marks it out of
   date once its inputs have changed.
6. **Claude on the rehearsal, on demand.** `A` opens a Claude session about the
   last rehearsal result. It never opens by itself. *(Alan)*
7. **`ghsa-manager status`** prints the set first, in order, with the same
   columns, and then the other drafts.
8. **`ghsa-manager rehearse`** runs the rehearsal and prints the result. The
   `M` key and the Claude session use the same code.

## Non-goals

- Clicking release, publishing advisories, cutting the release or tagging.
  These stay with Alan, outside the tool. The tool is still drafts-only.
- More than one set, or naming a set after a release version. *(Alan)*
- Picking the set automatically. The tool helps Alan sort and see; he decides.
- A "whose move is it" column. *(Alan)*
- Resolving collisions. The rehearsal reports them. Alan, or Claude when he
  asks it to, decides what to do.
- Favouring advisories that dropped out of an earlier set.

## Anti-goals

- **Leaking advisory details.** The state file holds only GHSA IDs, the set
  order and SHAs. It never holds titles, file names or conflict text. The
  rehearsal's details (which files conflicted) are shown on the screen and in
  `rehearse`'s output only.
- **Disturbing the security checkout.** The rehearsal never touches the
  checkout's working tree, branches or remotes, because sessions and Alan work
  there.
- **Embargoed code anywhere public.** Fork code fetched for the rehearsal stays
  in a private local repository. It's never pushed, not even to the mirror.
- **Losing the set on a bad fetch.** A failed or partial fetch never empties
  the set.

## Decided

- One set only. *(Alan)*
- The set sits at the top of the main screen with today's columns. *(Alan)*
- Picking happens in place on the main screen, with a sort key for the rest.
  *(Alan, option A)*
- Order means priority: the order Alan works through them and the order they
  merge in. The higher one wins a collision. *(Alan)*
- The tool runs the rehearsal with plain git. *(Alan)*
- The rehearsal treats each advisory as one step that merges all its PRs,
  because that's what clicking release does. *(Alan)*
- Claude looks at the rehearsal only when Alan presses a key. *(Alan)*
- **Fetching fork code uses HTTPS to github.com, with `gh auth git-credential`
  as git's credential helper.** git gets the token from `gh` directly, so
  the tool never handles it, and the rehearsal needs no YubiKey touches. The
  helper is set for the rehearsal's git commands only (`-c` on the command
  line or the bare repository's own config), never in Alan's global git
  config. *(Alan: "gh is fine")*

## Claude's calls (Alan can override)

- **Keys:** `s` toggles set membership, `J`/`K` move within the set, `S`
  cycles the sort, `M` runs the rehearsal and `A` opens Claude on it. The help
  line gains these.
- **Contributor:** the author of the advisory's oldest open fix PR. An advisory
  with no fix PRs has no contributor and sorts last in both PR-based sorts.
- **PR age:** the creation time of the advisory's oldest open fix PR. The tool
  fetches PR creation times along with the rest of the PR.
- **Grouped by contributor:** groups appear in order of each contributor's
  oldest PR. Within a group, the oldest PR comes first. Each group has a header
  line with the contributor's login and, when they already have something in
  the set, "(n in set)". This is a nudge towards one advisory per contributor.
  It doesn't enforce it.
- **The sort is remembered** in the state file, so it survives a restart.
- **Rehearsal algorithm.** For each target branch, the starting tip is the
  current upstream head. Going down the set:
  - fetch every fix PR's head;
  - merge each PR into its base branch's current tip (a three-way merge, as
    GitHub's merge button does);
  - if every PR of the advisory merges cleanly, the branch tips move on to the
    merge results, and the advisory is `clean`;
  - if any PR doesn't merge, none of that advisory's merges are kept. It drops,
    as it would on release day, and later advisories are tried without it.

  To report what a failed advisory collides with, for each failing PR:
  - retry it against the bare upstream head. If that fails too, the result is
    `conflicts with <branch>`;
  - otherwise, replay the clean entries above it cumulatively (upstream, then
    upstream + #1, then upstream + #1 + #2, and so on) and stop at the first
    one where the PR no longer merges. Report that entry's position. This also
    covers a PR that only collides with several entries together.

  When an advisory fails in more than one way, `conflicts with <branch>` wins,
  because it needs a rebase whatever happens. Otherwise the result names the
  highest-placed entry (the smallest N) across all its failing PRs. The
  conflicting file paths go to the screen (in memory) and to `rehearse`'s
  output, for the Claude session.
- **Upstream heads:** the rehearsal merges onto the real upstream branch heads,
  because that's what release day merges into. It looks them up through the
  API and fetches the public upstream into its bare repository.
- **Where the rehearsal works:** a bare repository of the tool's own, under
  `$XDG_STATE_HOME/ghsa-manager/rehearsal/<owner>_<repo>.git`, with the same
  `0700`/`0600` permissions as the rest of the state. Merges run with `git
  merge-tree --write-tree` and `git commit-tree`, so no working tree is needed.
  The tool creates the repository on first use.
- **What the rehearsal records:** the state file holds the last rehearsal's
  time, its inputs (the set order, each PR's head SHA and each base branch's
  upstream SHA) and each entry's result word (`clean`, `collides with 2`,
  `conflicts with release-4.0`, `nothing to merge`). None of these is advisory
  text. Conflicting file paths are never stored. Both `M` and
  `ghsa-manager rehearse` write this record, so the screen, `status` and the
  Claude session all see the same latest run. `status` prints the recorded
  MERGE column and never runs git itself.
- **Out of date:** the header shows "out of date" when the set order or any PR
  head differs from the recorded inputs. An upstream base that has moved since
  doesn't make it out of date, because `main` moves several times a day.
  Instead the header adds "upstream moved", the same way the first spec treats
  base movement as a note. Before the first run the header says "not run".
- **Pruning the set:** after a fully successful fetch, set entries that are no
  longer drafts (published, closed or withdrawn) are removed. Entries are never
  pruned after a failed or partial fetch.
- **The Claude session for the rehearsal** is a separate tmux window, not an
  advisory's window, because collisions involve several advisories:
  - its window name is `release-set`, and its tag `@ghsa_key` is `release-set`;
  - its session ID is a UUIDv5 of the upstream and `release-set`;
  - it runs in the security checkout, with no MCP servers, the same as the
    advisory sessions;
  - its starting prompt lists the set in order, by GHSA ID, fork and fix PR
    links, and tells it to run `ghsa-manager rehearse` to see the current
    result. Because sessions resume and the prompt is only sent the first
    time, the session always reads the result through the command, never from
    the prompt;
  - its rules are the advisory sessions' rules, plus: don't push changes to a
    fork's PR without Alan's say-so in the chat.
- **`rehearse` output:** one line per set entry with the result, followed by
  the conflicting paths for each failed entry. It exits non-zero only when the
  rehearsal couldn't run, not when it found collisions.

## Left to the builder

- The exact layout of the set section and its header, and the colours. Stay
  close to the mockup: the set first, then "other drafts".
- How the rehearsal's git commands are run and tested. Follow the existing
  injected command runner.
- How the rehearsal shows progress on the footer while it fetches and merges.
- Where the set and the rehearsal inputs live in the state file, keeping its
  locking and atomic writes.
