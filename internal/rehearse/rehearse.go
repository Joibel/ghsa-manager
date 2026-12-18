package rehearse

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/Joibel/ghsa-manager/internal/model"
)

// PR is one fix PR to merge: its number in the repository its advisory's PRs
// are in, and the upstream branch it targets.
type PR struct {
	Base   string
	Number int
}

// Entry is one advisory of the release set: releasing it merges all its PRs.
// Fork is the repository its PRs are in: its private fork, or the upstream once
// it's fixed in public.
type Entry struct {
	GHSA, Fork string
	PRs        []PR
}

// Entries turns the release set into rehearsal entries, keeping the set's order
// and each advisory's PR order. A merged public PR is already upstream, so it's
// left out.
func Entries(set []model.Advisory) []Entry {
	out := make([]Entry, 0, len(set))
	for _, a := range set {
		e := Entry{GHSA: a.ID, Fork: a.PRRepo}
		for _, p := range a.PRs {
			if p.Merged {
				continue
			}
			e.PRs = append(e.PRs, PR{Number: p.Number, Base: p.Base})
		}
		out = append(out, e)
	}
	return out
}

// Kind is how an entry fared in the rehearsal.
type Kind int

const (
	// Clean is an entry whose PRs all merged.
	Clean Kind = iota
	// Collides is an entry that merges onto upstream but not after an entry above it.
	Collides
	// Conflicts is an entry that doesn't merge onto upstream on its own.
	Conflicts
	// NothingToMerge is an entry with no PRs.
	NothingToMerge
)

// Outcome is one entry's result.
type Outcome struct {
	// Conflicts maps each branch a PR failed on to the conflicted paths; nil when
	// the entry is Clean or has nothing to merge. Never stored or logged.
	Conflicts map[string][]string
	GHSA      string
	// Branch is, for Conflicts, the branch it doesn't merge into on its own.
	Branch string
	Kind   Kind
	// With is, for Collides, the 1-based set position collided with.
	With int
}

// Word is the outcome's result word.
func (o Outcome) Word() string {
	switch o.Kind {
	case Clean:
		return "clean"
	case Collides:
		return "collides with " + strconv.Itoa(o.With)
	case Conflicts:
		return "conflicts with " + o.Branch
	case NothingToMerge:
		return "nothing to merge"
	}
	return ""
}

// Report is a rehearsal's result and what it merged.
type Report struct {
	At       time.Time
	Heads    map[string]string // model.HeadKey → the fetched SHA
	Bases    map[string]string // branch → the upstream SHA started from
	Outcomes []Outcome         // one per entry, in set order
}

// Record is the report as the state file keeps it: no conflict paths.
func (rep Report) Record() *model.Rehearsal {
	rec := &model.Rehearsal{
		At:      rep.At,
		Heads:   maps.Clone(rep.Heads),
		Bases:   maps.Clone(rep.Bases),
		Results: make(map[string]string, len(rep.Outcomes)),
		Order:   make([]string, 0, len(rep.Outcomes)),
	}
	for _, o := range rep.Outcomes {
		rec.Order = append(rec.Order, o.GHSA)
		rec.Results[o.GHSA] = o.Word()
	}
	return rec
}

// Timeout bounds a rehearsal, from the screen or the command line: it fetches
// every set PR, and the first one fetches upstream's whole history.
const Timeout = 15 * time.Minute

// Run merges the set in order onto upstream's branch heads, as releasing each
// advisory in turn would, and reports how each entry fared. An advisory with a
// PR that doesn't merge drops as a whole. A failure to fetch anything aborts
// the run.
func Run(ctx context.Context, r *Repo, upstream string, set []Entry, now time.Time) (Report, error) {
	unlock, err := r.Lock(ctx)
	if err != nil {
		return Report{}, err
	}
	rep, err := runLocked(ctx, r, upstream, set, now)
	if err = errors.Join(err, unlock()); err != nil {
		return Report{}, err
	}
	return rep, nil
}

// runLocked is Run with the lock held.
func runLocked(ctx context.Context, r *Repo, upstream string, set []Entry, now time.Time) (Report, error) {
	rh := &rehearsal{r: r, bases: map[string]string{}, heads: map[string]string{}}
	if err := rh.fetchBases(ctx, upstream, set); err != nil {
		return Report{}, err
	}
	if err := rh.fetchHeads(ctx, set); err != nil {
		return Report{}, err
	}
	rh.tips = maps.Clone(rh.bases)
	rep := Report{At: now, Heads: rh.heads, Bases: rh.bases, Outcomes: make([]Outcome, 0, len(set))}
	for i, e := range set {
		o, err := rh.step(ctx, i+1, e)
		if err != nil {
			return Report{}, err
		}
		rep.Outcomes = append(rep.Outcomes, o)
	}
	return rep, nil
}

// rehearsal is a run in progress.
type rehearsal struct {
	r     *Repo
	bases map[string]string // branch → the upstream SHA started from
	heads map[string]string // model.HeadKey → the fetched SHA
	tips  map[string]string // branch → its tip after the clean entries so far
	after []snapshot        // the tips after each clean entry, in set order
}

// snapshot is the branch tips after the clean entry at a 1-based set position.
type snapshot struct {
	tips map[string]string
	pos  int
}

// fetchBases fetches each distinct base branch from upstream into
// refs/upstream/<b>, one fetch per branch so a missing one names itself.
func (rh *rehearsal) fetchBases(ctx context.Context, upstream string, set []Entry) error {
	for _, e := range set {
		for _, p := range e.PRs {
			if _, ok := rh.bases[p.Base]; ok {
				continue
			}
			ref := "refs/upstream/" + p.Base
			if err := rh.r.Fetch(ctx, upstream, "+refs/heads/"+p.Base+":"+ref); err != nil {
				return fmt.Errorf("fetching upstream branch %s: %w", p.Base, err)
			}
			sha, err := rh.r.RevParse(ctx, ref)
			if err != nil {
				return err
			}
			rh.bases[p.Base] = sha
		}
	}
	return nil
}

// fetchHeads fetches each entry's PRs from its fork into refs/ghsa/<GHSA>/<n>.
// The refspecs force the update, as PRs are often force-pushed.
func (rh *rehearsal) fetchHeads(ctx context.Context, set []Entry) error {
	for _, e := range set {
		if len(e.PRs) == 0 {
			continue
		}
		refspecs := make([]string, 0, len(e.PRs))
		numbers := make([]string, 0, len(e.PRs))
		for _, p := range e.PRs {
			refspecs = append(refspecs, fmt.Sprintf("+refs/pull/%d/head:%s", p.Number, prRef(e.GHSA, p.Number)))
			numbers = append(numbers, "#"+strconv.Itoa(p.Number))
		}
		if err := rh.r.Fetch(ctx, e.Fork, refspecs...); err != nil {
			return fmt.Errorf("fetching %s %s: %w", e.GHSA, strings.Join(numbers, ", "), err)
		}
		for _, p := range e.PRs {
			sha, err := rh.r.RevParse(ctx, prRef(e.GHSA, p.Number))
			if err != nil {
				return err
			}
			rh.heads[model.HeadKey(e.GHSA, p.Number)] = sha
		}
	}
	return nil
}

func prRef(ghsa string, pr int) string {
	return fmt.Sprintf("refs/ghsa/%s/%d", ghsa, pr)
}

// step merges the entry at set position pos onto the current tips. If every PR
// merges, the tips move on; otherwise the entry drops as a whole.
func (rh *rehearsal) step(ctx context.Context, pos int, e Entry) (Outcome, error) {
	if len(e.PRs) == 0 {
		return Outcome{GHSA: e.GHSA, Kind: NothingToMerge}, nil
	}
	next := maps.Clone(rh.tips)
	var failed []PR
	conflicts := map[string][]string{}
	for _, p := range e.PRs {
		head := rh.heads[model.HeadKey(e.GHSA, p.Number)]
		tree, paths, err := rh.r.MergeTree(ctx, next[p.Base], head)
		if err != nil {
			return Outcome{}, err
		}
		if paths != nil {
			failed = append(failed, p)
			conflicts[p.Base] = append(conflicts[p.Base], paths...)
			continue
		}
		if next[p.Base], err = rh.r.CommitTree(ctx, tree, next[p.Base], head); err != nil {
			return Outcome{}, err
		}
	}
	if len(failed) == 0 {
		rh.tips = next
		rh.after = append(rh.after, snapshot{pos: pos, tips: maps.Clone(next)})
		return Outcome{GHSA: e.GHSA, Kind: Clean}, nil
	}
	o, err := rh.blame(ctx, e.GHSA, failed)
	if err != nil {
		return Outcome{}, err
	}
	o.Conflicts = conflicts
	return o, nil
}

// blame finds what a failed entry's PRs fail against. A PR that doesn't merge
// onto the upstream head conflicts with its branch, and the first such PR wins.
// Otherwise each PR collides with the first clean entry above it after which
// it no longer merges, and the highest-placed of those is named.
func (rh *rehearsal) blame(ctx context.Context, ghsa string, failed []PR) (Outcome, error) {
	collides := 0
	for _, p := range failed {
		head := rh.heads[model.HeadKey(ghsa, p.Number)]
		_, paths, err := rh.r.MergeTree(ctx, rh.bases[p.Base], head)
		if err != nil {
			return Outcome{}, err
		}
		if paths != nil {
			return Outcome{GHSA: ghsa, Kind: Conflicts, Branch: p.Base}, nil
		}
		pos, err := rh.breaker(ctx, p.Base, head)
		if err != nil {
			return Outcome{}, err
		}
		if pos == 0 {
			// It only fails against the advisory's own other PRs.
			return Outcome{GHSA: ghsa, Kind: Conflicts, Branch: p.Base}, nil
		}
		if collides == 0 || pos < collides {
			collides = pos
		}
	}
	return Outcome{GHSA: ghsa, Kind: Collides, With: collides}, nil
}

// breaker replays the clean entries cumulatively and returns the position of
// the first after which head no longer merges into branch, or 0 if none.
func (rh *rehearsal) breaker(ctx context.Context, branch, head string) (int, error) {
	prev := rh.bases[branch]
	for _, s := range rh.after {
		if s.tips[branch] == prev {
			continue // this entry didn't touch branch
		}
		prev = s.tips[branch]
		_, paths, err := rh.r.MergeTree(ctx, prev, head)
		if err != nil {
			return 0, err
		}
		if paths != nil {
			return s.pos, nil
		}
	}
	return 0, nil
}
