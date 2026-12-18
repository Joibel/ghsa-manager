package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func rehearsalFixture() ([]string, []Advisory, *Rehearsal) {
	advs := []Advisory{
		{ID: "GHSA-a", PRs: []FixPR{{Number: 1, Base: "main", HeadSHA: "aaa"}, {Number: 2, Base: "release-4.1", HeadSHA: "bbb"}}},
		{ID: "GHSA-b", PRs: []FixPR{{Number: 1, Base: "main", HeadSHA: "ccc"}}},
		{ID: "GHSA-c", PRs: []FixPR{{Number: 1, Base: "main", HeadSHA: "ddd"}}},
	}
	set := []string{"GHSA-b", "GHSA-a"}
	r := &Rehearsal{
		At:    time.Date(2026, 12, 4, 11, 42, 0, 0, time.UTC),
		Order: []string{"GHSA-b", "GHSA-a"},
		Heads: map[string]string{
			HeadKey("GHSA-a", 1): "aaa", HeadKey("GHSA-a", 2): "bbb", HeadKey("GHSA-b", 1): "ccc",
		},
		Bases: map[string]string{"main": "m1", "release-4.1": "r1"},
	}
	return set, advs, r
}

func TestFreshness(t *testing.T) {
	set, advs, r := rehearsalFixture()
	assert.Equal(t, NotRun, (*Rehearsal)(nil).Freshness(set, advs))
	assert.Equal(t, Current, r.Freshness(set, advs))

	assert.Equal(t, OutOfDate, r.Freshness([]string{"GHSA-a", "GHSA-b"}, advs), "reordered")
	assert.Equal(t, OutOfDate, r.Freshness([]string{"GHSA-b", "GHSA-a", "GHSA-c"}, advs), "set grew")
	assert.Equal(t, OutOfDate, r.Freshness([]string{"GHSA-b", "GHSA-a"}, advs[1:]), "set advisory gone")

	moved := append([]Advisory(nil), advs...)
	moved[0].PRs = []FixPR{{Number: 1, Base: "main", HeadSHA: "new"}, advs[0].PRs[1]}
	assert.Equal(t, OutOfDate, r.Freshness(set, moved), "head changed")

	added := append([]Advisory(nil), advs...)
	added[1].PRs = append([]FixPR{}, advs[1].PRs...)
	added[1].PRs = append(added[1].PRs, FixPR{Number: 9, Base: "release-4.0", HeadSHA: "eee"})
	assert.Equal(t, OutOfDate, r.Freshness(set, added), "PR added")

	gone := append([]Advisory(nil), advs...)
	gone[0].PRs = advs[0].PRs[:1]
	assert.Equal(t, OutOfDate, r.Freshness(set, gone), "PR gone")

	merged := append([]Advisory(nil), advs...)
	merged[1].PRs = append([]FixPR{}, advs[1].PRs...)
	merged[1].PRs = append(merged[1].PRs, FixPR{Number: 12345, Base: "release-4.0", HeadSHA: "fff", Public: true, Merged: true})
	assert.Equal(t, Current, r.Freshness(set, merged), "a merged PR isn't rehearsed")

	other := append([]Advisory(nil), advs...)
	other[2].PRs = []FixPR{{Number: 1, Base: "main", HeadSHA: "changed"}}
	assert.Equal(t, Current, r.Freshness(set, other), "advisories outside the set do not matter")
}

func TestUpstreamMoved(t *testing.T) {
	_, _, r := rehearsalFixture()
	assert.False(t, (*Rehearsal)(nil).UpstreamMoved(map[string]string{"main": "x"}))
	assert.False(t, r.UpstreamMoved(map[string]string{"main": "m1", "release-4.1": "r1"}))
	assert.True(t, r.UpstreamMoved(map[string]string{"main": "m1", "release-4.1": "r2"}))
	assert.False(t, r.UpstreamMoved(map[string]string{"main": "m1"}), "an unknown tip is not a move")
	assert.False(t, r.UpstreamMoved(nil))
}
