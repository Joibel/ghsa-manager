package releaseset

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/Joibel/ghsa-manager/internal/model"
	"github.com/Joibel/ghsa-manager/internal/state"
)

const (
	a = "GHSA-aaaa-bbbb-cccc"
	b = "GHSA-dddd-eeee-ffff"
	c = "GHSA-gggg-hhhh-iiii"
	d = "GHSA-jjjj-kkkk-llll"
)

func pr(author string, days int) model.FixPR {
	return model.FixPR{Author: author, CreatedAt: time.Date(2026, 12, 1+days, 0, 0, 0, 0, time.UTC)}
}

func adv(id string, prs ...model.FixPR) model.Advisory {
	return model.Advisory{ID: id, PRs: prs}
}

func ids(advs []model.Advisory) []string {
	out := make([]string, 0, len(advs))
	for _, x := range advs {
		out = append(out, x.ID)
	}
	return out
}

func TestNextSort(t *testing.T) {
	assert.Equal(t, ByPRAge, NextSort(ByAdvisory))
	assert.Equal(t, ByContributor, NextSort(ByPRAge))
	assert.Equal(t, ByAdvisory, NextSort(ByContributor))
	assert.Equal(t, ByAdvisory, NextSort("bogus"))
}

func TestToggle(t *testing.T) {
	s := state.Empty()
	assert.True(t, Toggle(s, a))
	assert.True(t, Toggle(s, b))
	assert.Equal(t, []string{a, b}, s.Set)
	assert.False(t, Toggle(s, a))
	assert.Equal(t, []string{b}, s.Set)
}

func TestMove(t *testing.T) {
	s := state.Empty()
	s.Set = []string{a, b, c}
	assert.True(t, Move(s, c, -1))
	assert.Equal(t, []string{a, c, b}, s.Set)
	assert.True(t, Move(s, a, -5))
	assert.Equal(t, []string{a, c, b}, s.Set)
	assert.True(t, Move(s, a, 9))
	assert.Equal(t, []string{c, b, a}, s.Set)
	assert.False(t, Move(s, d, 1))
}

func TestPrune(t *testing.T) {
	s := state.Empty()
	s.Set = []string{a, b}
	dropped := Prune(s, []model.Advisory{adv(a)})
	assert.Equal(t, []string{a}, s.Set)
	assert.Equal(t, []string{b}, dropped)
}

func TestContributor(t *testing.T) {
	assert.Equal(t, "ann", Contributor(adv(a, pr("bob", 5), pr("ann", 1))))
	assert.Empty(t, Contributor(adv(a)))
}

func TestArrange_Set(t *testing.T) {
	advs := []model.Advisory{adv(a), adv(b), adv(c)}
	l := Arrange(advs, []string{c, "GHSA-missing", a}, ByAdvisory)
	assert.Equal(t, []string{c, a}, ids(l.Set))
	assert.Equal(t, []string{c, a}, l.SetIDs())
	assert.Equal(t, []Group{{Advisories: []model.Advisory{advs[1]}}}, l.Others)
}

func TestArrange_ByAdvisory(t *testing.T) {
	l := Arrange([]model.Advisory{adv(a), adv(b)}, nil, ByAdvisory)
	assert.Len(t, l.Others, 1)
	assert.Empty(t, l.Others[0].Contributor)
	assert.Equal(t, []string{a, b}, ids(l.Others[0].Advisories))
}

func TestArrange_ByPRAge(t *testing.T) {
	advs := []model.Advisory{
		adv(a),
		adv(b, pr("x", 3)),
		adv(c, pr("y", 1), pr("y", 9)),
		adv(d, pr("z", 3)),
	}
	l := Arrange(advs, nil, ByPRAge)
	assert.Len(t, l.Others, 1)
	assert.Equal(t, []string{c, b, d, a}, ids(l.Others[0].Advisories))
}

func TestArrange_ByContributor(t *testing.T) {
	const e = "GHSA-mmmm-nnnn-oooo"
	advs := []model.Advisory{
		adv(a),
		adv(b, pr("bob", 5)),
		adv(c, pr("ann", 2)),
		adv(d, pr("bob", 1)),
		adv(e, pr("ann", 8)),
	}
	l := Arrange(advs, []string{e}, ByContributor)
	assert.Equal(t, []string{e}, ids(l.Set))
	if assert.Len(t, l.Others, 3) {
		assert.Equal(t, "bob", l.Others[0].Contributor)
		assert.Equal(t, []string{d, b}, ids(l.Others[0].Advisories))
		assert.Equal(t, 0, l.Others[0].InSet)
		assert.Equal(t, "ann", l.Others[1].Contributor)
		assert.Equal(t, []string{c}, ids(l.Others[1].Advisories))
		assert.Equal(t, 1, l.Others[1].InSet)
		assert.Empty(t, l.Others[2].Contributor)
		assert.Equal(t, []string{a}, ids(l.Others[2].Advisories))
	}
}
