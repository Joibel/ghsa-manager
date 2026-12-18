package rehearse

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Joibel/ghsa-manager/internal/model"
)

const (
	ghsa1 = "GHSA-1111-1111-1111"
	ghsa2 = "GHSA-2222-2222-2222"
	ghsa3 = "GHSA-3333-3333-3333"
)

// runAt is when the tests say the rehearsal ran.
func runAt() time.Time { return time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC) }

// forkOf is the name of an advisory's fork in the fixture.
func forkOf(ghsa string) string {
	return upstream + "-" + strings.ToLower(ghsa)
}

// entry is a set entry for ghsa with PRs given as number, base pairs.
func entry(ghsa string, prs ...PR) Entry {
	return Entry{GHSA: ghsa, Fork: forkOf(ghsa), PRs: prs}
}

// rehearse runs the rehearsal over f and fails the test on an error.
func rehearse(t *testing.T, f *fixture, set ...Entry) Report {
	t.Helper()
	rep, err := Run(t.Context(), openFixtureRepo(t, f), upstream, set, runAt())
	require.NoError(t, err)
	return rep
}

// words is each outcome's result word, in set order.
func words(rep Report) []string {
	out := make([]string, len(rep.Outcomes))
	for i, o := range rep.Outcomes {
		out[i] = o.Word()
	}
	return out
}

// upstreamHead is the fixture upstream's current head of branch.
func upstreamHead(f *fixture, branch string) string {
	return f.git(f.url(upstream), "rev-parse", "refs/heads/"+branch)
}

func TestEntries(t *testing.T) {
	set := []model.Advisory{
		{ID: ghsa2, Fork: forkOf(ghsa2), PRRepo: forkOf(ghsa2), PRs: []model.FixPR{{Number: 7, Base: "release-4.0"}, {Number: 3, Base: "main"}}},
		{ID: ghsa1},
	}
	assert.Equal(t, []Entry{
		{GHSA: ghsa2, Fork: forkOf(ghsa2), PRs: []PR{{Number: 7, Base: "release-4.0"}, {Number: 3, Base: "main"}}},
		{GHSA: ghsa1},
	}, Entries(set))
}

// A low advisory fixed in public merges its open upstream PRs, fetched from the
// upstream; a merged one is already there.
func TestEntries_Public(t *testing.T) {
	set := []model.Advisory{{
		ID: ghsa1, Severity: model.SeverityLow, Fork: forkOf(ghsa1), PRRepo: "example/upstream",
		PRs: []model.FixPR{{Number: 12345, Base: "main", Public: true}, {Number: 12347, Base: "release-4.1", Public: true, Merged: true}},
	}}
	assert.Equal(t, []Entry{
		{GHSA: ghsa1, Fork: "example/upstream", PRs: []PR{{Number: 12345, Base: "main"}}},
	}, Entries(set))
}

func TestRehearseClean(t *testing.T) {
	f := newFixture(t)
	head1 := f.forkPR(forkOf(ghsa1), 1, "main", map[string]string{"b.go": "package a\n\nconst B = 2\n"})
	head2 := f.forkPR(forkOf(ghsa2), 2, "main", map[string]string{"c.go": "package a\n\nconst C = 1\n"})

	rep := rehearse(t, f, entry(ghsa1, PR{Number: 1, Base: "main"}), entry(ghsa2, PR{Number: 2, Base: "main"}))
	assert.Equal(t, []string{"clean", "clean"}, words(rep))
	assert.Equal(t, []string{ghsa1, ghsa2}, []string{rep.Outcomes[0].GHSA, rep.Outcomes[1].GHSA})
	assert.Nil(t, rep.Outcomes[0].Conflicts)
	assert.Nil(t, rep.Outcomes[1].Conflicts)
	assert.Equal(t, map[string]string{model.HeadKey(ghsa1, 1): head1, model.HeadKey(ghsa2, 2): head2}, rep.Heads)
	assert.Equal(t, map[string]string{"main": upstreamHead(f, "main")}, rep.Bases)
	assert.Equal(t, runAt(), rep.At)
}

func TestRehearseCollides(t *testing.T) {
	f := newFixture(t)
	f.forkPR(forkOf(ghsa1), 1, "main", map[string]string{"a.go": "package a\n\nconst A = 2\n"})
	f.forkPR(forkOf(ghsa2), 2, "main", map[string]string{"a.go": "package a\n\nconst A = 3\n"})

	rep := rehearse(t, f, entry(ghsa1, PR{Number: 1, Base: "main"}), entry(ghsa2, PR{Number: 2, Base: "main"}))
	assert.Equal(t, []string{"clean", "collides with 1"}, words(rep))
	assert.Equal(t, Collides, rep.Outcomes[1].Kind)
	assert.Equal(t, 1, rep.Outcomes[1].With)
	assert.Equal(t, map[string][]string{"main": {"a.go"}}, rep.Outcomes[1].Conflicts)
}

func TestRehearseCollidesWithEarliestBreaker(t *testing.T) {
	f := newFixture(t)
	f.forkPR(forkOf(ghsa1), 1, "main", map[string]string{"b.go": "package a\n\nconst B = 2\n"})
	f.forkPR(forkOf(ghsa2), 2, "main", map[string]string{"a.go": "package a\n\nconst A = 2\n"})
	f.forkPR(forkOf(ghsa3), 3, "main", map[string]string{"a.go": "package a\n\nconst A = 3\n"})

	rep := rehearse(t, f, entry(ghsa1, PR{Number: 1, Base: "main"}), entry(ghsa2, PR{Number: 2, Base: "main"}), entry(ghsa3, PR{Number: 3, Base: "main"}))
	assert.Equal(t, []string{"clean", "clean", "collides with 2"}, words(rep))
}

func TestRehearseCollidesWithSeveral(t *testing.T) {
	f := newFixture(t)
	f.forkPR(forkOf(ghsa1), 1, "release-4.0", map[string]string{"a.go": "package a\n\nconst A = 2\n"})
	f.forkPR(forkOf(ghsa2), 2, "main", map[string]string{"a.go": "package a\n\nconst A = 3\n"})
	// Entry 3's first PR collides with #2, its second with #1: the higher-placed
	// entry is named, whatever the PR order.
	f.forkPR(forkOf(ghsa3), 31, "main", map[string]string{"a.go": "package a\n\nconst A = 4\n"})
	f.forkPR(forkOf(ghsa3), 32, "release-4.0", map[string]string{"a.go": "package a\n\nconst A = 5\n"})

	rep := rehearse(t, f,
		entry(ghsa1, PR{Number: 1, Base: "release-4.0"}),
		entry(ghsa2, PR{Number: 2, Base: "main"}),
		entry(ghsa3, PR{Number: 31, Base: "main"}, PR{Number: 32, Base: "release-4.0"}))
	assert.Equal(t, []string{"clean", "clean", "collides with 1"}, words(rep))
	assert.Equal(t, map[string][]string{"main": {"a.go"}, "release-4.0": {"a.go"}}, rep.Outcomes[2].Conflicts)
}

func TestRehearseConflictsWithUpstream(t *testing.T) {
	f := newFixture(t)
	f.forkPR(forkOf(ghsa1), 1, "main", map[string]string{"a.go": "package a\n\nconst A = 2\n"})
	f.forkPR(forkOf(ghsa2), 2, "main", map[string]string{"a.go": "package a\n\nconst A = 3\n"})
	f.forkPR(forkOf(ghsa2), 3, "release-4.0", map[string]string{"b.go": "package a\n\nconst B = 6\n"})
	f.commit(upstream, "release-4.0", map[string]string{"b.go": "package a\n\nconst B = 5\n"})

	// Entry 2's first PR collides with #1; its second needs a rebase, which wins.
	rep := rehearse(t, f, entry(ghsa1, PR{Number: 1, Base: "main"}), entry(ghsa2, PR{Number: 2, Base: "main"}, PR{Number: 3, Base: "release-4.0"}))
	assert.Equal(t, []string{"clean", "conflicts with release-4.0"}, words(rep))
	assert.Equal(t, Conflicts, rep.Outcomes[1].Kind)
	assert.Equal(t, "release-4.0", rep.Outcomes[1].Branch)
	assert.Equal(t, map[string][]string{"main": {"a.go"}, "release-4.0": {"b.go"}}, rep.Outcomes[1].Conflicts)
	assert.Equal(t, upstreamHead(f, "release-4.0"), rep.Bases["release-4.0"])
}

func TestRehearseDropsWholeAdvisory(t *testing.T) {
	f := newFixture(t)
	f.forkPR(forkOf(ghsa1), 1, "main", map[string]string{"a.go": "package a\n\nconst A = 2\n"})
	f.forkPR(forkOf(ghsa1), 2, "release-4.0", map[string]string{"b.go": "package a\n\nconst B = 6\n"})
	f.commit(upstream, "release-4.0", map[string]string{"b.go": "package a\n\nconst B = 5\n"})
	f.forkPR(forkOf(ghsa2), 3, "main", map[string]string{"a.go": "package a\n\nconst A = 3\n"})

	// Entry 1's main PR merges, but the advisory drops as a whole, so entry 2's
	// change to the same line is merged onto upstream main alone.
	rep := rehearse(t, f, entry(ghsa1, PR{Number: 1, Base: "main"}, PR{Number: 2, Base: "release-4.0"}), entry(ghsa2, PR{Number: 3, Base: "main"}))
	assert.Equal(t, []string{"conflicts with release-4.0", "clean"}, words(rep))
	assert.Equal(t, map[string][]string{"release-4.0": {"b.go"}}, rep.Outcomes[0].Conflicts)
}

func TestRehearseNothingToMerge(t *testing.T) {
	f := newFixture(t)
	f.forkPR(forkOf(ghsa2), 2, "main", map[string]string{"a.go": "package a\n\nconst A = 2\n"})
	f.forkPR(forkOf(ghsa3), 3, "main", map[string]string{"a.go": "package a\n\nconst A = 3\n"})

	rep := rehearse(t, f, Entry{GHSA: ghsa1}, entry(ghsa2, PR{Number: 2, Base: "main"}), entry(ghsa3, PR{Number: 3, Base: "main"}))
	assert.Equal(t, []string{"nothing to merge", "clean", "collides with 2"}, words(rep))
	assert.Equal(t, NothingToMerge, rep.Outcomes[0].Kind)
	assert.Nil(t, rep.Outcomes[0].Conflicts)
}

func TestRehearseRefetches(t *testing.T) {
	f := newFixture(t)
	f.forkPR(forkOf(ghsa1), 1, "main", map[string]string{"b.go": "package a\n\nconst B = 2\n"})
	r := openFixtureRepo(t, f)
	set := []Entry{entry(ghsa1, PR{Number: 1, Base: "main"})}
	_, err := Run(t.Context(), r, upstream, set, runAt())
	require.NoError(t, err)

	// Upstream moves on and the PR is force-pushed onto the new head: the next
	// run merges what's there now.
	f.commit(upstream, "main", map[string]string{"c.go": "package a\n"})
	head := f.forkPR(forkOf(ghsa1), 1, "main", map[string]string{"b.go": "package a\n\nconst B = 3\n"})
	rep, err := Run(t.Context(), r, upstream, set, runAt())
	require.NoError(t, err)
	assert.Equal(t, []string{"clean"}, words(rep))
	assert.Equal(t, head, rep.Heads[model.HeadKey(ghsa1, 1)])
	assert.Equal(t, upstreamHead(f, "main"), rep.Bases["main"])
}

func TestRehearseUnfetchablePR(t *testing.T) {
	f := newFixture(t)
	f.forkPR(forkOf(ghsa1), 1, "main", map[string]string{"b.go": "package a\n\nconst B = 2\n"})

	rep, err := Run(t.Context(), openFixtureRepo(t, f), upstream,
		[]Entry{entry(ghsa1, PR{Number: 1, Base: "main"}, PR{Number: 9, Base: "main"})}, runAt())
	require.Error(t, err)
	assert.Contains(t, err.Error(), ghsa1)
	assert.Contains(t, err.Error(), "#9")
	assert.Empty(t, rep.Outcomes)
}

func TestRehearseMissingBase(t *testing.T) {
	f := newFixture(t)
	f.forkPR(forkOf(ghsa1), 1, "main", map[string]string{"b.go": "package a\n\nconst B = 2\n"})

	rep, err := Run(t.Context(), openFixtureRepo(t, f), upstream,
		[]Entry{entry(ghsa1, PR{Number: 1, Base: "release-9.9"})}, runAt())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "release-9.9")
	assert.Empty(t, rep.Outcomes)
}

func TestRecord(t *testing.T) {
	rep := Report{
		At: runAt(),
		Outcomes: []Outcome{
			{GHSA: ghsa1, Kind: NothingToMerge},
			{GHSA: ghsa2, Kind: Conflicts, Branch: "release-4.0", Conflicts: map[string][]string{"release-4.0": {"b.go"}}},
			{GHSA: ghsa3, Kind: Collides, With: 2, Conflicts: map[string][]string{"main": {"a.go"}}},
		},
		Heads: map[string]string{model.HeadKey(ghsa2, 2): "abc", model.HeadKey(ghsa3, 3): "def"},
		Bases: map[string]string{"main": "123", "release-4.0": "456"},
	}
	assert.Equal(t, &model.Rehearsal{
		At:    runAt(),
		Order: []string{ghsa1, ghsa2, ghsa3},
		Heads: map[string]string{model.HeadKey(ghsa2, 2): "abc", model.HeadKey(ghsa3, 3): "def"},
		Bases: map[string]string{"main": "123", "release-4.0": "456"},
		Results: map[string]string{
			ghsa1: "nothing to merge",
			ghsa2: "conflicts with release-4.0",
			ghsa3: "collides with 2",
		},
	}, rep.Record())
	assert.Equal(t, "clean", Outcome{Kind: Clean}.Word())
}
