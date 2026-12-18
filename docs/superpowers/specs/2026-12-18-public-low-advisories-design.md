# Low advisories in public: design

## Why

Alan has decided that low-severity advisories are worked on in public. Their fix goes in an
ordinary public PR on the upstream, where upstream CI runs it, instead of a PR in a temporary
private fork run through the mirror. The embargo costs more than it protects at that severity.
*(Alan, 2026-12-18: "This is fine.")*

The first advisories done this way each have a draft PR against `main`, labelled `cherry-pick/4.0`
and `cherry-pick/4.1`, and a comment on the advisory linking to it.

The advisory itself stays a private draft until it is published. That covers its text, its
reporter, the proof of concept and which public PR fixes which GHSA.

## Decided *(Alan)*

- **Which advisories:** those whose severity is `low`. Every other advisory keeps the private-fork
  flow unchanged.
- **Finding the public PRs:** any link to an upstream PR (`https://github.com/<upstream>/pull/<n>`)
  in a comment on the advisory.
- **What public text may say:** the PR, its commits and its branch describe the bug and the fix
  plainly. They never include the GHSA ID, the reporter, the proof of concept or any link to the
  advisory.
- **A low advisory with a fork:** it shows "move public" and keeps showing its fork's PRs until a
  public PR is linked. From then on, only the public PRs count. The tool never offers a new fork
  for a low advisory.
- **Pushing:** a low advisory's Claude session may push a branch to Alan's own fork of the
  upstream and open a draft PR, labelled for cherry-pick, but only after Alan agrees in the chat.
  It never pushes to the upstream itself.

## Claude's calls

- **Status words for a low advisory:** "no public PR" when there's no fork and no linked PR,
  "move public" when there's a fork and no linked PR. Once a PR is linked, the usual "needs CI",
  "needs review", "ready" and "checklist" apply.
- **Merged PRs** stay listed, marked "merged", and count as green and approved. Closed PRs that
  weren't merged are left out.
- **Cherry-picks:** a `cherry-pick/X.Y` label on a linked PR covers `release-X.Y` in the
  checklist's branches item. The cherry-pick PRs the bot opens after the merge aren't linked, so
  they aren't tracked.
- **CI** is read from the upstream's own `CI` workflow (`ci-build.yaml`) runs for the PR's head,
  using the same checks as for the mirror: a green run must show the base it merged, and skipped
  test jobs are listed. The tool doesn't start runs, because upstream CI runs on every push. `c`,
  `t`/`B`, `x` and `R` say so instead of acting, and these PRs never count against the runner cap.
- **Rehearsal:** the open linked PRs are fetched from the upstream's `refs/pull/<n>/head`. Merged
  ones are already on the branch, so they are skipped, and they don't count towards whether the
  rehearsal is current.
- **Layout:** the fork cell reads "public". A public PR's longer number takes its room from the
  AUTHOR cell, so the CI and REVIEWS columns stay put.
- **Claude session:** the prompt tells the session that the fix is public, gives the rules above,
  and gives the text for Alan to post as the linking comment (sessions still never comment on the
  advisory). The other rules (no comments, no publishing, no state changes, CVSS 4.0, one credit
  per user) stay.
