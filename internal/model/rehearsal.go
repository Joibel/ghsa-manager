package model

import (
	"fmt"
	"maps"
	"slices"
	"time"
)

// Rehearsal is the last merge rehearsal's inputs and result words.
type Rehearsal struct {
	Heads   map[string]string `json:"heads"`   // HeadKey → the SHA merged
	Bases   map[string]string `json:"bases"`   // branch → the upstream SHA merged onto
	Results map[string]string `json:"results"` // GHSA → result word
	At      time.Time         `json:"at"`
	Order   []string          `json:"order"`
}

// HeadKey names one fix PR of one advisory, e.g. "GHSA-aaaa-bbbb-cccc#12".
func HeadKey(ghsa string, pr int) string {
	return fmt.Sprintf("%s#%d", ghsa, pr)
}

// Freshness says whether a rehearsal still describes the release set.
type Freshness int

// The rehearsal's freshness.
const (
	NotRun Freshness = iota
	Current
	OutOfDate
)

// Freshness is NotRun for a nil record. It is OutOfDate when the record's
// order differs from set, or when the set's current PRs (by HeadKey and
// HeadSHA, from advs) differ in any way from the recorded heads, including a
// PR added or gone and a set advisory missing from advs. A merged public PR
// isn't rehearsed, so it doesn't count. Otherwise Current.
func (r *Rehearsal) Freshness(set []string, advs []Advisory) Freshness {
	if r == nil {
		return NotRun
	}
	if !slices.Equal(r.Order, set) {
		return OutOfDate
	}
	heads := map[string]string{}
	for _, id := range set {
		i := slices.IndexFunc(advs, func(a Advisory) bool { return a.ID == id })
		if i < 0 {
			return OutOfDate
		}
		for _, p := range advs[i].PRs {
			if !p.Merged {
				heads[HeadKey(id, p.Number)] = p.HeadSHA
			}
		}
	}
	if !maps.Equal(heads, r.Heads) {
		return OutOfDate
	}
	return Current
}

// UpstreamMoved reports whether some recorded base has a known tip in tips
// that differs from the one merged onto. An unknown tip is not a move.
func (r *Rehearsal) UpstreamMoved(tips map[string]string) bool {
	if r == nil {
		return false
	}
	for branch, base := range r.Bases {
		if tip, ok := tips[branch]; ok && tip != base {
			return true
		}
	}
	return false
}
