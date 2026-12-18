package render

import (
	"bytes"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Joibel/ghsa-manager/internal/model"
	"github.com/Joibel/ghsa-manager/internal/source"
)

const (
	h1  = "1111111111111111111111111111111111111111"
	old = "0000000000000000000000000000000000000000"
)

func fetchedAt() time.Time { return time.Date(2026, 11, 26, 14, 0, 0, 0, time.UTC) }

func snapshot() source.Snapshot {
	fetched := fetchedAt()
	greenCI := model.CI{State: model.CIGreen, RunHeadSHA: h1, FinishedAt: fetched.Add(-2 * time.Hour)}
	return source.Snapshot{FetchedAt: fetched, Advisories: []model.Advisory{
		{ID: "GHSA-aaaa-bbbb-cccc", Fork: "o/r", PRs: []model.FixPR{
			{Number: 1, Base: "main", HeadSHA: h1, CI: greenCI, Author: "mallory-fixer",
				Reviews: []model.Review{{User: "alice", State: "APPROVED", CommitID: old}}},
			{Number: 2, Base: "release-4.1", HeadSHA: h1,
				CI:      model.CI{State: model.CIRed, RunHeadSHA: h1, FinishedAt: fetched.Add(-time.Hour), SkippedTestJobs: []string{"E2E UI (root)"}},
				Reviews: []model.Review{{User: "bob", State: "CHANGES_REQUESTED", CommitID: h1}}},
		}},
		{ID: "GHSA-dddd-eeee-ffff", Fork: "o/r", Summary: "Token leak via redirect", PRs: []model.FixPR{
			{Number: 1, Base: "main", HeadSHA: h1, CI: greenCI,
				Reviews: []model.Review{{User: "carol", State: "APPROVED", CommitID: h1}}},
		}},
		{ID: "GHSA-gggg-hhhh-iiii"},
	}}
}

func TestPlain(t *testing.T) {
	var buf bytes.Buffer
	snap := snapshot()
	require.NoError(t, Plain(&buf, snap, []string{"GHSA-dddd-eeee-ffff"}, Checklists(snap, nil, 2), nil, nil))
	want := ` Q  GHSA                 STATE          REL  BRANCH       PR   AUTHOR          CI                             REVIEWS
 ·  GHSA-aaaa-bbbb-cccc  needs CI       0/6  fork ✓
                                             main         #1   mallory-fixer   ✓ green 2h ago                 alice approved (stale)
                                             release-4.1  #2                   ✗ red 1h ago (skipped: E2E UI (root)) ✗ bob changes requested
 1  GHSA-dddd-eeee-ffff  checklist 0/6  0/6  fork ✓  Token leak via redirect
                                             main         #1                   ✓ green 2h ago                 ✓ carol approved
 ·  GHSA-gggg-hhhh-iiii  no fork        0/6
`
	assert.Equal(t, want, buf.String())
}

// A low advisory fixed in public shows "public" for its fork, and its PRs'
// longer numbers take their room from AUTHOR, so CI stays in its column.
func TestPlainPublic(t *testing.T) {
	var buf bytes.Buffer
	snap := source.Snapshot{FetchedAt: fetchedAt(), Advisories: []model.Advisory{
		{ID: "GHSA-pppp-pppp-pppp", Severity: model.SeverityLow, Fork: "o/r", PRs: []model.FixPR{
			{Number: 12345, Base: "main", HeadSHA: h1, Public: true, Author: "mallory-the-fixer"},
			{Number: 12347, Base: "release-4.1", HeadSHA: h1, Public: true, Merged: true},
		}},
		{ID: "GHSA-qqqq-qqqq-qqqq", Severity: model.SeverityLow, Fork: "o/q"},
		{ID: "GHSA-ffff-ffff-ffff", Severity: model.SeverityLow},
	}}
	require.NoError(t, Plain(&buf, snap, nil, Checklists(snap, nil, 2), nil, nil))
	want := ` Q  GHSA                 STATE          REL  BRANCH       PR   AUTHOR          CI                             REVIEWS
 ·  GHSA-pppp-pppp-pppp  needs CI       0/6  public
                                             main         #12345 mallory-the-… never
                                             release-4.1  #12347               ✓ merged
 ·  GHSA-qqqq-qqqq-qqqq  move public    0/6  fork ✓
 ·  GHSA-ffff-ffff-ffff  no public PR   0/6
`
	assert.Equal(t, want, buf.String())
}

func TestCIText(t *testing.T) {
	now := fetchedAt()
	assert.Equal(t, "never", CIText(model.FixPR{HeadSHA: h1}, now))
	assert.Equal(t, "never (start failed: conflicts with main; rebase the GHSA PR)",
		CIText(model.FixPR{HeadSHA: h1, StartError: "conflicts with main; rebase the GHSA PR"}, now),
		"a PR that never ran still shows why it couldn't start")
	assert.Equal(t, "● running", CIText(model.FixPR{HeadSHA: h1, CI: model.CI{State: model.CIRunning, RunHeadSHA: h1}}, now))
	assert.Equal(t, "✓ green 5m ago (stale)", CIText(model.FixPR{HeadSHA: h1, CI: model.CI{State: model.CIGreen, RunHeadSHA: old, FinishedAt: now.Add(-5 * time.Minute)}}, now))
	assert.Equal(t, "? unconfirmed 3d ago (base moved)", CIText(model.FixPR{HeadSHA: h1, CI: model.CI{
		State: model.CIUnconfirmed, RunHeadSHA: h1, FinishedAt: now.Add(-72 * time.Hour), MergedBaseSHA: "aaa1111", CurrentBaseSHA: "bbb2222",
	}}, now))
}

func TestPlainChecklist(t *testing.T) {
	snap := snapshot()
	snap.Advisories[1].CVEID = "CVE-2026-1"
	snap.Advisories[0].CVEID = "CVE-2026-2"
	var buf bytes.Buffer
	require.NoError(t, Plain(&buf, snap, nil, Checklists(snap, nil, 2), nil, nil))
	out := buf.String()
	assert.Contains(t, out, "checklist 1/6")
	assert.Contains(t, out, "needs CI")
	assert.Regexp(t, `GHSA-aaaa-bbbb-cccc  needs CI +1/6`, out)
	assert.Regexp(t, `GHSA-dddd-eeee-ffff  checklist 1/6 +1/6`, out)
}

func TestSetHeader(t *testing.T) {
	r := &model.Rehearsal{At: time.Date(2026, 12, 4, 11, 42, 0, 0, time.UTC)}
	today := time.Date(2026, 12, 4, 23, 0, 0, 0, time.UTC)
	assert.Equal(t, "RELEASE SET · 3 picked · rehearsal 11:42 (current)", SetHeader(3, r, model.Current, false, today))
	assert.Equal(t, "RELEASE SET · 3 picked · rehearsal 11:42 (out of date)", SetHeader(3, r, model.OutOfDate, false, today))
	assert.Equal(t, "RELEASE SET · 3 picked · rehearsal not run", SetHeader(3, nil, model.NotRun, false, today))
	assert.Equal(t, "RELEASE SET · 2 picked · rehearsal 11:42 (current) · upstream moved", SetHeader(2, r, model.Current, true, today))
	// A run from another day says which.
	later := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	assert.Equal(t, "RELEASE SET · 3 picked · rehearsal 4 Dec 11:42 (current)", SetHeader(3, r, model.Current, false, later))
	assert.Equal(t, "RELEASE SET · 3 picked · rehearsal 4 Dec 11:42 (out of date)", SetHeader(3, r, model.OutOfDate, false, later))
	// The day is now's: 23:30 UTC on 4 Dec is 5 Dec in Tokyo.
	tokyo := time.FixedZone("JST", 9*3600)
	late := &model.Rehearsal{At: time.Date(2026, 12, 4, 23, 30, 0, 0, time.UTC)}
	assert.Equal(t, "RELEASE SET · 1 picked · rehearsal 08:30 (current)", SetHeader(1, late, model.Current, false, time.Date(2026, 12, 5, 10, 0, 0, 0, tokyo)))
	assert.Equal(t, "OTHER DRAFTS · 23", OthersHeader(23))
}

func TestMergeText(t *testing.T) {
	r := &model.Rehearsal{Results: map[string]string{"GHSA-a": "clean"}}
	assert.Equal(t, "clean", MergeText(r, "GHSA-a"))
	assert.Equal(t, "–", MergeText(r, "GHSA-b"))
	assert.Equal(t, "–", MergeText(nil, "GHSA-a"))
}

func TestPlainReleaseSet(t *testing.T) {
	snap := snapshot()
	snap.UpstreamTips = map[string]string{"main": "m2"}
	set := []string{"GHSA-gggg-hhhh-iiii", "GHSA-aaaa-bbbb-cccc"}
	reh := &model.Rehearsal{
		At:    time.Date(2026, 11, 26, 11, 42, 0, 0, time.UTC),
		Order: set,
		Heads: map[string]string{
			model.HeadKey("GHSA-aaaa-bbbb-cccc", 1): h1, model.HeadKey("GHSA-aaaa-bbbb-cccc", 2): h1,
		},
		Bases:   map[string]string{"main": "m1"},
		Results: map[string]string{"GHSA-gggg-hhhh-iiii": "nothing to merge", "GHSA-aaaa-bbbb-cccc": "conflicts with release-4.10"},
	}
	var buf bytes.Buffer
	require.NoError(t, Plain(&buf, snap, nil, Checklists(snap, nil, 2), set, reh))
	out := buf.String()
	lines := strings.Split(out, "\n")
	assert.Equal(t, "RELEASE SET · 2 picked · rehearsal 11:42 (current) · upstream moved", lines[0])
	assert.Regexp(t, `^ 1  ·  GHSA-gggg-hhhh-iiii  no fork +0/6 +nothing to merge$`, lines[2])
	assert.Regexp(t, `^ 2  ·  GHSA-aaaa-bbbb-cccc  needs CI +0/6 +conflicts with release-4.10 +fork ✓$`, lines[3])
	assert.Regexp(t, `^ +main +#1 +mallory-fixer`, lines[4])
	assert.Regexp(t, `^ +release-4.1 +#2`, lines[5])
	assert.Equal(t, "OTHER DRAFTS · 1", lines[6])
	assert.Contains(t, lines[8], "GHSA-dddd-eeee-ffff")
}

func TestPlainReleaseSetSkipsPublished(t *testing.T) {
	// The set's first advisory was published, so the rehearsal ran on the rest.
	snap := snapshot()
	set := []string{"GHSA-zzzz-zzzz-zzzz", "GHSA-dddd-eeee-ffff"}
	reh := &model.Rehearsal{
		At:      fetchedAt().Add(-time.Minute),
		Order:   []string{"GHSA-dddd-eeee-ffff"},
		Heads:   map[string]string{model.HeadKey("GHSA-dddd-eeee-ffff", 1): h1},
		Results: map[string]string{"GHSA-dddd-eeee-ffff": "clean"},
	}
	var buf bytes.Buffer
	require.NoError(t, Plain(&buf, snap, nil, Checklists(snap, nil, 2), set, reh))
	assert.Equal(t, "RELEASE SET · 1 picked · rehearsal 13:59 (current)", strings.Split(buf.String(), "\n")[0])
}

func TestPlainReleaseSetColumns(t *testing.T) {
	snap := snapshot()
	set := []string{"GHSA-aaaa-bbbb-cccc"}
	reh := &model.Rehearsal{Results: map[string]string{"GHSA-aaaa-bbbb-cccc": "conflicts with release-4.10"}}
	var buf bytes.Buffer
	require.NoError(t, Plain(&buf, snap, nil, Checklists(snap, nil, 2), set, reh))
	lines := strings.Split(buf.String(), "\n")
	// The fork cell and the PR rows' BRANCH column start in the same place.
	col := func(line, sub string) int {
		before, _, found := strings.Cut(line, sub)
		require.True(t, found)
		return utf8.RuneCountInString(before)
	}
	assert.Equal(t, col(lines[2], "fork ✓"), col(lines[3], "main"))
}
