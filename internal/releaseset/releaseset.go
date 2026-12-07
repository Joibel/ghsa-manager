// Package releaseset holds the release set's rules: the ordered list of
// advisories planned for the next release, and how the screen arranges the
// rest. It's pure: it changes a state.State and talks to nothing.
package releaseset

import (
	"slices"

	"github.com/Joibel/ghsa-manager/internal/model"
	"github.com/Joibel/ghsa-manager/internal/state"
)

// Sort is how the advisories outside the set are ordered.
type Sort string

// The sort orders, in the order NextSort cycles through them.
const (
	ByAdvisory    Sort = ""
	ByPRAge       Sort = "pr-age"
	ByContributor Sort = "contributor"
)

// NextSort returns the sort after s; an unknown sort gives ByAdvisory.
func NextSort(s Sort) Sort {
	switch s {
	case ByAdvisory:
		return ByPRAge
	case ByPRAge:
		return ByContributor
	case ByContributor:
		return ByAdvisory
	default:
		return ByAdvisory
	}
}

// Toggle appends the advisory at the bottom of the set, or removes it.
func Toggle(s *state.State, id string) bool {
	if i := slices.Index(s.Set, id); i >= 0 {
		s.Set = slices.Delete(s.Set, i, i+1)
		return false
	}
	s.Set = append(s.Set, id)
	return true
}

// Move shifts the advisory by delta places, clamping at the ends. It returns
// false when the advisory isn't in the set.
func Move(s *state.State, id string, delta int) bool {
	i := slices.Index(s.Set, id)
	if i < 0 {
		return false
	}
	j := min(max(i+delta, 0), len(s.Set)-1)
	s.Set = slices.Delete(s.Set, i, i+1)
	s.Set = slices.Insert(s.Set, j, id)
	return true
}

// Prune drops set IDs that aren't in advs and returns them.
func Prune(s *state.State, advs []model.Advisory) []string {
	var dropped []string
	kept := s.Set[:0]
	for _, id := range s.Set {
		if slices.ContainsFunc(advs, func(a model.Advisory) bool { return a.ID == id }) {
			kept = append(kept, id)
		} else {
			dropped = append(dropped, id)
		}
	}
	s.Set = kept
	return dropped
}

// oldestPR returns the advisory's oldest fix PR by CreatedAt; the first wins a tie.
func oldestPR(a model.Advisory) (model.FixPR, bool) {
	if len(a.PRs) == 0 {
		return model.FixPR{}, false
	}
	oldest := a.PRs[0]
	for _, p := range a.PRs[1:] {
		if p.CreatedAt.Before(oldest.CreatedAt) {
			oldest = p
		}
	}
	return oldest, true
}

// Contributor is the author of the advisory's oldest fix PR, or "" with no PRs.
func Contributor(a model.Advisory) string {
	p, _ := oldestPR(a)
	return p.Author
}

// Group is the advisories of one contributor. InSet counts the set's
// advisories by that contributor.
type Group struct {
	Contributor string
	Advisories  []model.Advisory
	InSet       int
}

// Layout is the screen's arrangement: the set in order, then everything else.
type Layout struct {
	Set    []model.Advisory
	Others []Group
}

// SetIDs are the IDs of the set's advisories in order: the set a rehearsal
// runs on.
func (l Layout) SetIDs() []string {
	ids := make([]string, len(l.Set))
	for i, a := range l.Set {
		ids[i] = a.ID
	}
	return ids
}

// compareAge orders advisories by their oldest PR, oldest first, those with no
// PRs last.
func compareAge(a, b model.Advisory) int {
	pa, oka := oldestPR(a)
	pb, okb := oldestPR(b)
	switch {
	case !oka && !okb:
		return 0
	case !oka:
		return 1
	case !okb:
		return -1
	}
	return pa.CreatedAt.Compare(pb.CreatedAt)
}

// Arrange puts the set's advisories first, in set order, skipping IDs missing
// from advs. The rest are ordered by sort; ties keep advs order.
func Arrange(advs []model.Advisory, set []string, sort Sort) Layout {
	var l Layout
	for _, id := range set {
		if i := slices.IndexFunc(advs, func(a model.Advisory) bool { return a.ID == id }); i >= 0 {
			l.Set = append(l.Set, advs[i])
		}
	}
	var others []model.Advisory
	for _, a := range advs {
		if !slices.Contains(set, a.ID) {
			others = append(others, a)
		}
	}
	switch sort {
	case ByPRAge:
		slices.SortStableFunc(others, compareAge)
		l.Others = oneGroup(others)
	case ByContributor:
		l.Others = byContributor(others, l.Set)
	case ByAdvisory:
		l.Others = oneGroup(others)
	default:
		l.Others = oneGroup(others)
	}
	return l
}

func oneGroup(advs []model.Advisory) []Group {
	if len(advs) == 0 {
		return nil
	}
	return []Group{{Advisories: advs}}
}

func byContributor(others, inSet []model.Advisory) []Group {
	slices.SortStableFunc(others, compareAge)
	var groups []Group
	for _, a := range others {
		c := Contributor(a)
		i := slices.IndexFunc(groups, func(g Group) bool { return g.Contributor == c })
		if i < 0 {
			groups = append(groups, Group{Contributor: c})
			i = len(groups) - 1
		}
		groups[i].Advisories = append(groups[i].Advisories, a)
	}
	for i := range groups {
		for _, a := range inSet {
			if Contributor(a) == groups[i].Contributor {
				groups[i].InSet++
			}
		}
	}
	// Groups appear in order of their first (oldest) advisory, so only the
	// no-PRs group needs moving to the end.
	slices.SortStableFunc(groups, func(a, b Group) int {
		switch {
		case a.Contributor == "" && b.Contributor != "":
			return 1
		case a.Contributor != "" && b.Contributor == "":
			return -1
		}
		return 0
	})
	return groups
}
