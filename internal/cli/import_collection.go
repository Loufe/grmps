package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/reconcile"
	"github.com/spf13/cobra"
)

type importMatchOptions struct {
	Previous, Output string
	Match            importplan.MatchOptions
}
type importPrepareOptions struct {
	Mapping, Output, Expect string
	Choices, Evidence       string
	Convert                 importplan.PrepareOptions
	DryRun                  bool
	Limits                  planmodel.PlanLimits
}

func (o importPrepareOptions) validate() error {
	if !o.DryRun && o.Output == "" {
		return fault.InvalidInput(errors.New("--output is required unless --dry-run"))
	}
	return planmodel.ValidateReviewHash(o.Expect)
}

func (a *app) collectionImportCommands() []*cobra.Command {
	return []*cobra.Command{a.collectionReviewCommand(), a.collectionFamilyReviewCommand(), a.collectionCaptureCommand(), a.collectionEvidenceCommand(), a.collectionMatchCommand(), a.collectionDiffCommand(), a.collectionPrepareCommand()}
}

const collectionMatchHelp = "Compares each selected person with people already in the tree by name, sex, dates and relatives and saves the suggestions in a new mapping file. Nothing is approved automatically: set each records[].action to existing (with ref), create or omit, and settle any family and supporting-record candidates the same way. For a later export of the same collection, pass the fully applied plan with --mapping to reuse its choices and see what changed."

const collectionMatchExample = "  grmps import match branch.json --output matches.json\n  grmps import match next-branch.json --mapping applied-plan.json --output next-matches.json"

func (a *app) collectionMatchCommand() *cobra.Command {
	var match importMatchOptions
	matching := pathArgument(&cobra.Command{
		Use:     "match BUNDLE",
		Short:   "Suggest existing people for each bundle person and save a mapping to edit",
		Long:    collectionMatchHelp,
		Example: collectionMatchExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			bundle, prior, err := loadImportMatch(cmd.Context(), args[0], match.Previous)
			if err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				mapping, err := importplan.MatchCollection(ctx, client, bundle, prior, match.Match)
				if err != nil {
					return nil, err
				}
				if err := writeNewJSON(match.Output, mapping); err != nil {
					return nil, err
				}
				if a.raw {
					return mapping, nil
				}
				value := mapping.Summary()
				value.Mapping = match.Output
				return value, nil
			})
		},
	}, 0, completeFile)
	fileFlag(matching, &match.Previous, "mapping", "Fully applied import plan from this server/tree; reuse scoped identities with fresh target reads")
	savedFileFlag(matching, &match.Output, "output", "New private mapping file (refuse overwrites)")
	matching.Flags().BoolVar(&match.Match.CreateUnmatched, "create-unmatched", false, "Approve creation of selected people with no name or same-surname birth-year candidates")
	matching.Flags().BoolVar(&match.Match.IncludeOppositeSex, "include-opposite-sex", false, "Show name and surname candidates whose known sex differs from the source person, with a sex conflict")
	matching.Flags().BoolVar(&match.Match.DeferBoundaries, "defer-boundaries", false, "Explicitly omit all unselected relatives; report deferred family links")
	requireFlags(matching, "output")
	return matching
}

const collectionDiffHelp = "Compares a new selection with the source as it was when the plan was applied and with the current Gramps records, listing additions, changes, possible replacements and records missing from the new selection. Suggestions never approve replacing or deleting anything. Nothing is written; unresolved items exit nonzero after the report."

const collectionDiffExample = "  grmps import diff next-branch.json --mapping applied-plan.json"

func (a *app) collectionDiffCommand() *cobra.Command {
	var previousDiff string
	diff := pathArgument(&cobra.Command{
		Use:     "diff BUNDLE --mapping APPLIED_PLAN",
		Short:   "Show what changed since a collection was last imported",
		Long:    collectionDiffHelp,
		Example: collectionDiffExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			bundle, prior, err := loadImportMatch(cmd.Context(), args[0], previousDiff)
			if err != nil {
				return err
			}
			return a.runPartial(cmd, a.timeout, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				mapping, err := importplan.MatchCollection(ctx, client, bundle, prior, importplan.MatchOptions{})
				if err != nil {
					return nil, err
				}
				value := mapping.Summary()
				if err := mapping.Comparison.ValidateReview(nil); err != nil {
					return value, err
				}
				if !value.Ready {
					return value, fmt.Errorf("identity review required; save import match --mapping %s --output MATCHES and resolve records[].action before preparation", previousDiff)
				}
				return value, nil
			})
		},
	}, 0, completeFile)
	fileFlag(diff, &previousDiff, "mapping", "Fully applied import plan with its saved source baseline and verified target snapshots")
	requireFlags(diff, "mapping")
	return diff
}

const collectionPrepareHelp = "Converts the bundle using the choices in the mapping and saves a plan for reconcile apply; it never writes to Gramps. Existing facts are kept and incoming names, events and evidence are added alongside them. Preview with --dry-run and acknowledge each listed limitation or source change with --accept-omission or --accept-change; no plan is saved until every item is resolved."

const collectionPrepareExample = "  grmps import prepare branch.json --mapping matches.json --dry-run\n  grmps import prepare branch.json --mapping matches.json --output plan.json"

func (a *app) collectionPrepareCommand() *cobra.Command {
	var prep importPrepareOptions
	preparing := pathArgument(&cobra.Command{
		Use:     "prepare BUNDLE --mapping MATCHES --output PLAN",
		Short:   "Turn a collection bundle and its edited mapping into a reconciliation plan",
		Long:    collectionPrepareHelp,
		Example: collectionPrepareExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options := prep
			options.Limits = a.limits
			var err error
			options.Convert.Accept, err = expandReferences(cmd, options.Convert.Accept)
			if err != nil {
				return err
			}
			options.Convert.AcceptChanges, err = expandReferences(cmd, options.Convert.AcceptChanges)
			if err != nil {
				return err
			}
			if err := options.validate(); err != nil {
				return err
			}
			input, err := importplan.LoadCollectionPreparation(cmd.Context(), args[0], options.Mapping)
			if err != nil {
				return err
			}
			if err := a.scopeImportMedia(input.Bundle, &options.Convert.MediaRoot); err != nil {
				return err
			}
			if options.Choices != "" {
				choices, err := decodeFlag[map[string]importplan.MatchChoice](cmd, "choices", options.Choices)
				if err != nil {
					return err
				}
				if err := input.Mapping.ApplyChoices(choices); err != nil {
					return fault.InvalidInput(err)
				}
			}
			if options.Evidence != "" {
				evidence, err := decodeFlag[importplan.EvidenceReview](cmd, "evidence", options.Evidence)
				if err != nil {
					return err
				}
				options.Convert.Evidence = &evidence
			}
			return a.runPartial(cmd, a.timeout, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				plan, report, err := runImportPrepare(ctx, client, input, options)
				if a.raw && !prep.DryRun && err == nil {
					return plan, nil
				}
				return report, err
			})
		},
	}, 0, completeFile)
	fileFlag(preparing, &prep.Mapping, "mapping", "Edited mapping from import match")
	inputFlag(preparing, &prep.Choices, "choices", "Reviewed match choices by source ref, as JSON, @FILE or @-")
	inputFlag(preparing, &prep.Evidence, "evidence", "Bundle-bound citation locators, shared documents, and checked media metadata or transcripts, as JSON, @FILE or @-")
	savedFileFlag(preparing, &prep.Output, "output", "New private reconciliation file (refuse overwrites)")
	directoryFlag(preparing, &prep.Convert.MediaRoot, "media-root", "Relocated media root; verify against the original manifest")
	preparing.Flags().StringArrayVar(&prep.Convert.Accept, "accept-omission", nil, "Acknowledge an exact CODE:SOURCE, @FILE/@- list, or code with --expect (repeatable)")
	preparing.Flags().StringArrayVar(&prep.Convert.CorrectLinks, "correct-link", nil, "Apply one comparison.link_corrections key after checking its before/after and primary effects; requires an unchanged source-owned link (repeatable)")
	preparing.Flags().StringArrayVar(&prep.Convert.AcceptChanges, "accept-change", nil, "Acknowledge an exact source-change key, @FILE/@- list, or code with --expect (repeatable; preserve/append only)")
	attachReviewFlags(preparing, expectOptional, &prep.DryRun, &prep.Expect, "Validate conversion and reconciliation planning without saving or applying a plan")
	checkPlanLimits(preparing)
	requireFlags(preparing, "mapping")
	return preparing
}

// scopeImportMedia confines a bundle's embedded media root as well as an
// explicit --media-root, without altering the bundle's bound checksum.
func (a *app) scopeImportMedia(bundle collection.Bundle, mediaRoot *string) error {
	if !a.env.Scope.Remote {
		return nil
	}
	root := *mediaRoot
	if root == "" {
		root = bundle.MediaRoot
	}
	if root == "" {
		return nil
	}
	var err error
	*mediaRoot, err = a.env.Scope.inFolder("bundle media root", root, "")
	return err
}
func writeNewJSON(path string, value any) error {
	data, err := resource.Encode(value)
	if err != nil {
		return err
	}
	return atomicfile.Create(path, atomicfile.Bytes(data))
}
func loadImportMatch(ctx context.Context, path, previous string) (collection.Bundle, *planmodel.Reconciliation, error) {
	b, err := collection.LoadBundle(ctx, path)
	var pathErr *os.PathError
	if err != nil && ctx.Err() == nil && !errors.As(err, &pathErr) {
		return b, nil, fault.InvalidInput(err)
	}
	if err != nil {
		return b, nil, err
	}
	var prior *planmodel.Reconciliation
	if previous != "" {
		v, err := reconcile.Load(ctx, previous)
		if err != nil {
			return b, nil, err
		}
		prior = &v
	}
	return b, prior, nil
}
func runImportPrepare(ctx context.Context, client *gramps.Client, input importplan.CollectionPreparation, o importPrepareOptions) (planmodel.Reconciliation, output.Text, error) {
	prepared, err := reconcile.PrepareLoadedCollection(ctx, client, input, reconcile.CollectionPrepareOptions{Expect: o.Expect, Convert: o.Convert, DryRun: o.DryRun, Limits: o.Limits})
	if err == nil && !o.DryRun {
		if err = reconcile.Create(o.Output, prepared.Plan); err == nil {
			prepared.Preview.Plan = o.Output
			return prepared.Plan, prepared.Preview, nil
		}
		if prepared.Report != nil {
			prepared.Report.Ready = false
		}
	}
	if prepared.Report == nil {
		return prepared.Plan, nil, err
	}
	return prepared.Plan, importPreparation{prepared.Report}, err
}

// importPreparation supplies the CLI flags that publish a reviewed plan.
type importPreparation struct {
	*importplan.PreparationReport
}

func (r importPreparation) ReviewPreview() write.PreviewHead {
	return write.PreviewHead{DryRun: r.DryRun, ReviewHash: r.ReviewHash}
}

func (r importPreparation) ApplyFlags() []string { return []string{"output"} }
