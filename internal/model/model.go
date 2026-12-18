// Package model holds ghsa-manager's view of the draft advisories, and the
// pure rules that turn it into status words. Nothing here talks to GitHub.
package model

import (
	"strings"
	"time"
)

// Review is a PR review. Only APPROVED and CHANGES_REQUESTED states count;
// others (COMMENTED, DISMISSED, PENDING) are ignored.
type Review struct {
	User     string
	State    string
	CommitID string
}

// Review states that count.
const (
	ReviewApproved         = "APPROVED"
	ReviewChangesRequested = "CHANGES_REQUESTED"
)

// Stale reports whether the review was given on a head other than head.
func (r Review) Stale(head string) bool { return r.CommitID != head }

// CIState is the result of a PR's latest mirror CI run.
type CIState int

// The CI states, in no particular order.
const (
	CINever CIState = iota
	CIRunning
	CIGreen
	CIRed
	CICancelled
	CIUnconfirmed
)

// CI is a PR's latest mirror CI run.
type CI struct {
	// StartedAt is when the run's latest attempt started (a re-run starts a new
	// attempt of the same run).
	StartedAt  time.Time
	FinishedAt time.Time
	RunURL     string
	// RunHeadSHA is the fix head the run tested.
	RunHeadSHA string
	// MergedBaseSHA is the base the run's merge commit was built on, read from
	// the run's log; "" when unknown. It may be abbreviated.
	MergedBaseSHA string
	// CurrentBaseSHA is the mirror base branch's tip now.
	CurrentBaseSHA string
	// SkippedTestJobs are unit or e2e test jobs the run skipped.
	SkippedTestJobs []string
	RunID           int64
	State           CIState
}

// RecordedBase is the base the tool triggered a mirror branch's run against. It
// applies to run RunID once known, and before that to any run that started at
// or after Since. Runs other people start are judged on their own merged base.
type RecordedBase struct {
	Since time.Time `json:"since"`
	SHA   string    `json:"sha"`
	RunID int64     `json:"run_id,omitempty"`
}

// For returns the recorded SHA if it applies to the given run, else "".
func (r RecordedBase) For(runID int64, runStarted time.Time) string {
	switch {
	case r.SHA == "":
		return ""
	case r.RunID != 0:
		if r.RunID == runID {
			return r.SHA
		}
		return ""
	case !runStarted.Before(r.Since):
		return r.SHA
	}
	return ""
}

// Stale reports whether the run tested a head other than head.
func (c CI) Stale(head string) bool { return c.RunHeadSHA != "" && c.RunHeadSHA != head }

// BaseMoved reports whether the base has moved since the run merged it. It is a
// note, not staleness: main moves several times a day.
func (c CI) BaseMoved() bool {
	return c.MergedBaseSHA != "" && c.CurrentBaseSHA != "" && !shaMatch(c.MergedBaseSHA, c.CurrentBaseSHA)
}

// FixPR is an open fix PR in an advisory's temporary private fork, or, for an
// advisory fixed in public, an open or merged upstream PR linked from its
// comments.
type FixPR struct {
	// CreatedAt is when the PR was opened.
	CreatedAt time.Time
	Reviews   []Review
	// Author is the login of whoever opened the PR.
	Author  string
	Base    string
	HeadSHA string
	URL     string
	Title   string
	// StartError is why the tool couldn't start CI for this PR, if it couldn't.
	StartError string
	// CherryPicks are the release branches its cherry-pick/X.Y labels ask
	// for, as release-X.Y. Only public PRs carry them.
	CherryPicks []string
	CI          CI
	Number      int
	// Public is true for an upstream PR, false for one in the private fork.
	Public bool
	// Merged is true for a public PR that has merged.
	Merged bool
}

// Vulnerability is one entry of an advisory's affected packages.
type Vulnerability struct {
	Package string
	Range   string
	// Patched is patched_versions, or first_patched_version.identifier when
	// that's empty.
	Patched string
}

// Credit is one person credited on an advisory.
type Credit struct {
	User  string
	Type  string
	State string
}

// ReleaseBranch is an upstream release-X.Y branch.
type ReleaseBranch struct {
	Name  string
	Major int
	Minor int
	// GA is true when a vX.Y.0 tag exists.
	GA bool
}

// SeverityLow is the severity whose advisories are fixed in public.
const SeverityLow = "low"

// Advisory is a draft security advisory and its fix PRs: its fork's, or, once
// it's fixed in public, the upstream PRs its comments link to.
type Advisory struct {
	// CreatedAt orders the screen: oldest advisory first.
	CreatedAt time.Time
	ID        string
	Summary   string
	URL       string
	// Fork is the temporary private fork's full name; "" when there is none.
	Fork string
	// Severity is GitHub's severity word: low, medium, high or critical.
	Severity string
	// PRRepo is the repository its PRs are in: the fork, or the upstream once
	// it's fixed in public.
	PRRepo string
	PRs    []FixPR
	// Description is the advisory's body text.
	Description string
	CVSSVector  string
	CVEID       string
	Vulns       []Vulnerability
	Credits     []Credit
	CVSSScore   float64
}

// Public reports whether the advisory is worked on in public: a low
// advisory's fix is a public upstream PR, not one in a private fork.
func (a Advisory) Public() bool { return a.Severity == SeverityLow }

// FixedInPublic reports whether the advisory's fix PRs are public upstream PRs.
func (a Advisory) FixedInPublic() bool {
	for _, p := range a.PRs {
		if p.Public {
			return true
		}
	}
	return false
}

// shaMatch reports whether two SHAs name the same commit, allowing either to be
// abbreviated.
func shaMatch(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

// NormalizeID returns an advisory ID in GitHub's form, "GHSA-" then lowercase
// ("GHSA-abcd-efgh-ijkl"), whatever case it arrived in. ghsa-ci.sh prints IDs
// fully upper-cased.
func NormalizeID(id string) string {
	if len(id) < 5 || !strings.EqualFold(id[:5], "GHSA-") {
		return id
	}
	return "GHSA-" + strings.ToLower(id[5:])
}
