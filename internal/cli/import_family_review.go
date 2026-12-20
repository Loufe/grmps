package cli

import (
	"context"
	"fmt"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/collection/readers"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/output"
	"github.com/spf13/cobra"
)

func (a *app) collectionFamilyReviewCommand() *cobra.Command {
	var family, bundlePath, mediaRoot string
	var children bool
	var people []string
	cmd := pathArgument(&cobra.Command{
		Use:     "family-review FILE --family FAMILY",
		Short:   "Review one source family against live relatives and their evidence",
		Long:    "Finds one source family using full Ancestry IDs from live family members. Review parents and optionally children, including sibling candidates and shared evidence. Save a bundle only for explicitly chosen source people. With --media-root only family originals are hashed. Counts describe source dependencies, not final writes. Use import match and import prepare to review identities and confirm the actual write workload.",
		Example: "  grmps import family-review tree.rmtree --family F0001 --include-children\n  grmps import family-review tree.rmtree --family F0001 --include-children --person person:42 --output child.json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if (bundlePath == "") != (len(people) == 0) {
				return fault.InvalidInput(fmt.Errorf("--person and --output must be used together"))
			}
			snapshot, err := readers.Read(cmd.Context(), args[0], collection.ReadOptions{})
			if err != nil {
				return err
			}
			return a.runPartial(cmd, a.timeout, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				report, bundle, err := importplan.ReviewFamily(ctx, client, snapshot, family, children, people, mediaRoot)
				if err == nil && bundlePath != "" {
					err = writeNewJSON(bundlePath, bundle)
					if err == nil {
						report.Bundle = bundlePath
					}
				}
				return report, err
			})
		},
	}, 0, completeFile)
	cmd.Flags().StringVar(&family, "family", "", "Live Gramps family ID or handle")
	cmd.Flags().BoolVar(&children, "include-children", false, "Review source children and compare live siblings")
	cmd.Flags().StringArrayVar(&people, "person", nil, "Source person:ID from the reviewed family (repeatable)")
	savedFileFlag(cmd, &bundlePath, "output", "New private bundle for selected people (refuse overwrites)")
	directoryFlag(cmd, &mediaRoot, "media-root", "Directory containing the source media originals")
	requireFlags(cmd, "family")
	return cmd
}
