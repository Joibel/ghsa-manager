package rehearse

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// Print writes the report for the rehearse command: one line per entry, in set
// order, with its position and result word, and under a failed entry its
// conflicting paths, one line per branch. The paths go to w only: they are
// never stored or logged.
func Print(w io.Writer, rep Report) error {
	var b strings.Builder
	for i, o := range rep.Outcomes {
		fmt.Fprintf(&b, " %d  %s  %s\n", i+1, o.GHSA, o.Word())
		for _, branch := range slices.Sorted(maps.Keys(o.Conflicts)) {
			fmt.Fprintf(&b, "      %s: %s\n", branch, strings.Join(o.Conflicts[branch], ", "))
		}
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("writing the rehearsal: %w", err)
	}
	return nil
}
