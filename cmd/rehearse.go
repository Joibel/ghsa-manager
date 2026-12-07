package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Joibel/ghsa-manager/internal/config"
	"github.com/Joibel/ghsa-manager/internal/mirror"
	"github.com/Joibel/ghsa-manager/internal/rehearse"
	"github.com/Joibel/ghsa-manager/internal/releaseset"
	"github.com/Joibel/ghsa-manager/internal/source"
	"github.com/Joibel/ghsa-manager/internal/state"
)

// NewRehearseCmd rehearses the release set's merge, records the result words
// in the state file and prints the result with the conflicting paths. upstream
// and mirror point at the root command's flags.
func NewRehearseCmd(upstream, mirrorRepo *string) *cobra.Command {
	return &cobra.Command{
		Use:   "rehearse",
		Short: "Merge the release set in order in a private local repository and print how each advisory fares",
		Long: `rehearse merges the release set's fix PRs, in set order, onto upstream's
branches in a private repository under the state directory, and prints each
advisory's result with the paths that conflict. It never pushes anything and
never touches the security checkout. It exits non-zero only when the
rehearsal couldn't run, not when it finds collisions.`,
		RunE: func(c *cobra.Command, _ []string) error {
			cfg, err := config.Load(config.Path(), *upstream, *mirrorRepo)
			if err != nil {
				return err
			}
			repos := cfg.Repos
			client, err := newClient(c.Context())
			if err != nil {
				return err
			}
			statePath := state.Path(repos.Upstream.String())
			st, err := state.Load(statePath)
			if err != nil {
				return fmt.Errorf("reading local state: %w", err)
			}
			snap := source.New(client, mirror.NewFacts(client, nil, repos.Mirror), repos).Fetch(c.Context(), st.Bases)
			if snap.Err != nil {
				return fmt.Errorf("fetching advisories: %w", snap.Err)
			}
			set := releaseset.Arrange(snap.Advisories, st.Set, releaseset.Sort(st.Sort)).Set
			if len(set) == 0 {
				if _, err = fmt.Fprintln(c.OutOrStdout(), "the release set is empty"); err != nil {
					return fmt.Errorf("writing the rehearsal: %w", err)
				}
				return nil
			}
			ctx, cancel := context.WithTimeout(c.Context(), rehearse.Timeout)
			defer cancel()
			rep, err := rehearseSet(ctx, repos.Upstream, set)
			if err != nil {
				return fmt.Errorf("rehearsing the release set: %w", err)
			}
			if err = state.Update(statePath, func(s *state.State) error { s.Rehearsal = rep.Record(); return nil }); err != nil {
				return fmt.Errorf("recording the rehearsal: %w", err)
			}
			return rehearse.Print(c.OutOrStdout(), rep)
		},
	}
}
