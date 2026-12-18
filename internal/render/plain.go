package render

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Joibel/ghsa-manager/internal/model"
	"github.com/Joibel/ghsa-manager/internal/releaseset"
	"github.com/Joibel/ghsa-manager/internal/source"
)

// The release set's rows are today's advisory row with the set position before
// it and the MERGE cell after REL. The TUI lays its rows out through
// ColumnHeader, AdvisoryLine and PRLine.
const (
	advisoryRow = " %-2s %-20s %-14s %-4s %s"
	// MergeWidth fits the longest result word, "conflicts with release-4.10".
	MergeWidth = 27
	// setRow is advisoryRow with POS first and MERGE after REL.
	setRow = " %-2s" + " %-2s %-20s %-14s %-4s %-*s %s"
	// prIndent puts a PR row's BRANCH under the fork cell of an advisory row;
	// a set row's fork cell is setExtra columns further right.
	prIndent = 45
	setExtra = 3 + MergeWidth + 1
	prRow    = "%-12s %-4s %-*s %-30s %s"
	// numberWidth and authorWidth are the PR and AUTHOR cells' widths. A
	// longer number, such as a public PR's, takes its room from AUTHOR.
	numberWidth = 4
	authorWidth = 15
	// stateCol is where an advisory row's STATE cell starts, StateWidth its
	// width; a set row's is setStateExtra columns further right, after POS.
	stateCol      = 25
	StateWidth    = 14
	setStateExtra = 3
)

// QueueLabel is an advisory's queue cell: its 1-based position, or "·".
func QueueLabel(id string, queue []string) string {
	for i, q := range queue {
		if q == id {
			return fmt.Sprint(i + 1)
		}
	}
	return "·"
}

// MergeText is an advisory's MERGE cell: its recorded result word, or "–".
// The word is shown even when the record is out of date; the set header says so.
func MergeText(r *model.Rehearsal, ghsa string) string {
	if r != nil {
		if w, ok := r.Results[ghsa]; ok {
			return w
		}
	}
	return "–"
}

// SetHeader is the release set's heading line. The rehearsal's time carries
// its day too when that isn't now's day, in now's zone.
func SetHeader(n int, r *model.Rehearsal, f model.Freshness, moved bool, now time.Time) string {
	s := fmt.Sprintf("RELEASE SET · %d picked · rehearsal ", n)
	switch f {
	case model.NotRun:
		s += "not run"
	case model.Current:
		s += runTime(r.At, now) + " (current)"
	case model.OutOfDate:
		s += runTime(r.At, now) + " (out of date)"
	}
	if moved {
		s += " · upstream moved"
	}
	return s
}

// runTime is at's clock time, after its day when that isn't now's.
func runTime(at, now time.Time) string {
	at = at.In(now.Location())
	y, m, d := at.Date()
	if ny, nm, nd := now.Date(); y != ny || m != nm || d != nd {
		return Day(at) + " " + at.Format("15:04")
	}
	return at.Format("15:04")
}

// OthersHeader is the heading of the drafts not in the set.
func OthersHeader(n int) string {
	return fmt.Sprintf("OTHER DRAFTS · %d", n)
}

// Plain writes the snapshot as layout A, without colour. With a non-empty set
// the set comes first, in set order, with its rehearsal; the other drafts
// follow in advisory order.
func Plain(w io.Writer, snap source.Snapshot, queue []string, lists map[string]model.Checklist,
	set []string, reh *model.Rehearsal) error {
	var b strings.Builder
	layout := releaseset.Arrange(snap.Advisories, set, releaseset.ByAdvisory)
	if len(layout.Set) == 0 {
		fmt.Fprintln(&b, ColumnHeader(false))
		for _, a := range snap.Advisories {
			writeAdvisory(&b, snap, a, queue, lists[a.ID], nil)
		}
	} else {
		fmt.Fprintln(&b, SetHeader(len(layout.Set), reh, reh.Freshness(layout.SetIDs(), snap.Advisories), reh.UpstreamMoved(snap.UpstreamTips), snap.FetchedAt))
		fmt.Fprintln(&b, ColumnHeader(true))
		for i, a := range layout.Set {
			writeAdvisory(&b, snap, a, queue, lists[a.ID], &SetCells{Pos: i + 1, Merge: MergeText(reh, a.ID)})
		}
		var others []model.Advisory
		for _, g := range layout.Others {
			others = append(others, g.Advisories...)
		}
		fmt.Fprintln(&b, OthersHeader(len(others)))
		fmt.Fprintln(&b, ColumnHeader(false))
		for _, a := range others {
			writeAdvisory(&b, snap, a, queue, lists[a.ID], nil)
		}
	}
	if snap.Err != nil {
		fmt.Fprintf(&b, "error: %v\n", snap.Err)
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("writing status: %w", err)
	}
	return nil
}

// SetCells are the extra cells of a release set row: its 1-based position
// and its MERGE cell.
type SetCells struct {
	Merge string
	Pos   int
}

// ColumnHeader is the column heading line, with the set's extra columns when
// inSet.
func ColumnHeader(inSet bool) string {
	if inSet {
		return fmt.Sprintf(setRow+"%-12s %-4s %-15s %-30s %s", "#", "Q", "GHSA", "STATE", "REL", MergeWidth, "MERGE", "", "BRANCH", "PR", "AUTHOR", "CI", "REVIEWS")
	}
	return fmt.Sprintf(advisoryRow+"%-12s %-4s %-15s %-30s %s", "Q", "GHSA", "STATE", "REL", "", "BRANCH", "PR", "AUTHOR", "CI", "REVIEWS")
}

// AdvisoryLine lays out an advisory row up to and including its fork cell,
// with the set's cells when set isn't nil. The TUI passes status and rel
// already padded and coloured.
func AdvisoryLine(q, id, status, rel, fork string, set *SetCells) string {
	if set != nil {
		return fmt.Sprintf(setRow, fmt.Sprint(set.Pos), q, id, status, rel, MergeWidth, set.Merge, fork)
	}
	return fmt.Sprintf(advisoryRow, q, id, status, rel, fork)
}

// PRLine is a fix PR's row, indented to sit under its advisory's fork cell.
// mark, if any, sits under the advisory's STATE cell: the TUI says there
// whether the PR is queued for CI, passing it already padded to StateWidth
// and coloured.
func PRLine(p model.FixPR, now time.Time, inSet bool, mark string) string {
	state := stateCol
	if inSet {
		state += setStateExtra
	}
	lead := strings.Repeat(" ", state)
	if mark != "" {
		lead += mark + strings.Repeat(" ", prIndent-stateCol-StateWidth)
	} else {
		lead += strings.Repeat(" ", prIndent-stateCol)
	}
	if inSet {
		lead += strings.Repeat(" ", setExtra-setStateExtra)
	}
	num := fmt.Sprintf("#%d", p.Number)
	author := authorWidth - max(0, len(num)-numberWidth)
	return lead + fmt.Sprintf(prRow, p.Base, num, author, Truncate(p.Author, author), CIText(p, now), ReviewsText(p))
}

// writeAdvisory writes an advisory's row and its PR rows. set is nil for a
// draft outside the release set.
func writeAdvisory(b *strings.Builder, snap source.Snapshot, a model.Advisory, queue []string, cl model.Checklist, set *SetCells) {
	q := QueueLabel(a.ID, queue)
	fork := ForkText(a)
	if q != "·" && len(a.PRs) > 1 && a.MainNotGreen() {
		fork += "  ⚠ main not green"
	}
	line := strings.TrimRight(AdvisoryLine(q, a.ID, StatusText(a, cl), CountText(cl), fork, set), " ")
	if a.Summary != "" {
		line += "  " + Truncate(a.Summary, DefaultTitleWidth)
	}
	b.WriteString(line + "\n")
	for _, p := range a.PRs {
		b.WriteString(strings.TrimRight(PRLine(p, snap.FetchedAt, set != nil, ""), " ") + "\n")
	}
}
