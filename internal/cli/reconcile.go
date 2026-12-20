package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Loufe/grmps/internal/connect"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
	"github.com/Loufe/grmps/internal/write/reconcile"
	"github.com/spf13/cobra"
)

type reconcilePrepareOptions struct {
	input, output string
}
type reconcilePrimaryRepairOptions struct {
	step   int
	dryRun bool
}

const reconciliationPrepareHelp = `Each operation gives a record type, an input patch and, for an existing record, its ref; a key names a new record as $key for later operations. Citations, notes and media take a to list of records to attach to; events take event_links, each with a to subject, reference input such as role and optional primary selection. Operations can also transfer an event reference or merge records last. Nothing is written; check the plan with reconcile check, then run reconcile apply. docs/design.md describes every field.`

func (a *app) reconcileCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "reconcile",
		Short: "Prepare, check and apply saved plans of record changes",
	}
	root.AddCommand(a.reconcileStatusCommand(), a.reconcileApplyCommand(), a.reconcileCheckCommand(), a.reconcileVerifyCommand())
	root.AddCommand(terminalOnly(a.reconcilePrepareCommand()), terminalOnly(a.reconcileRecoverMediaCommand()), terminalOnly(a.reconcileRepairPrimaryCommand()))
	return root
}

// scopeImportPlan checks paths inside a plan before any of its media is read.
func (s Scope) scopeImportPlan(plan *planmodel.Reconciliation) error {
	if !s.Remote {
		return nil
	}
	if plan.Provenance == nil || len(plan.Merges) > 0 {
		return fault.InvalidInput(errors.New("MCP reconciliation requires a selective import plan without merges"))
	}
	for i := range plan.Uploads {
		upload := &plan.Uploads[i]
		file, err := s.inFolder(fmt.Sprintf("plan media original %d", i+1), upload.File, "")
		if err != nil {
			return err
		}
		upload.File = file
	}
	return nil
}

const reconcilePrepareExample = "  grmps reconcile prepare --input @operations.json --output plan.json\n  grmps reconcile prepare --input '{\"operations\":[{\"type\":\"source\",\"key\":\"reg\",\"input\":{\"title\":\"Baptisms 1870-1890\"}},{\"type\":\"citation\",\"input\":{\"source_handle\":\"$reg\",\"page\":\"p. 12\"},\"to\":[\"event:E0001\"]}]}' --output plan.json"

func (a *app) reconcilePrepareCommand() *cobra.Command {
	var options reconcilePrepareOptions
	prepare := &cobra.Command{
		Use:     "prepare --input JSON|@FILE|@- --output PLAN",
		Short:   "Save a plan of record changes from a JSON list of operations",
		Long:    reconciliationPrepareHelp,
		Example: reconcilePrepareExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			request, err := decodeFlag[struct {
				Operations []planmodel.Operation `json:"operations"`
			}](cmd, "input", options.input)
			if err != nil {
				return err
			}
			prepare, err := reconcile.PrepareOperations(request.Operations)
			if err != nil {
				return fault.InvalidInput(err)
			}
			return a.runPartial(cmd, a.timeout, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return runReconcilePrepare(ctx, client, prepare, options.output, a.limits)
			})
		},
	}
	inputFlag(prepare, &options.input, "input", "JSON operation list, @FILE or @-")
	requireFlags(prepare, "input")
	savedFileFlag(prepare, &options.output, "output", "New private plan file (refuse overwrites)")
	requireFlags(prepare, "output")
	checkPlanLimits(prepare)
	return prepare
}

const reconcileStatusHelp = "Reads saved progress, the next phase, uploads needing recovery and who holds the write lock. Completed plans show result IDs by operation key for records the plan kept. Saved progress can lag behind the tree. Use reconcile check to compare the plan with live records."

const reconcileStatusExample = "  grmps reconcile status plan.json\n  grmps reconcile status plan.json --jq '.results.parent.gramps_id' -r"

func (a *app) reconcileStatusCommand() *cobra.Command {
	return pathArgument(&cobra.Command{
		Use:     "status PLAN",
		Short:   "Show a plan's saved progress and who holds the write lock, offline",
		Long:    reconcileStatusHelp,
		Example: reconcileStatusExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			lockPath, err := connect.LockPath(a.connection(a.timeout))
			if err != nil {
				return err
			}
			value, err := runReconcileStatus(cmd.Context(), args[0], lockPath)
			if err != nil {
				return err
			}
			return a.outputValue(cmd, value)
		},
	}, 0, completeFile)
}

const reconcileRepairPrimaryHelp = "Use when apply stops because Gramps reordered a person's events and changed their main birth or death. This fixes that person's event order in the plan to keep the original choices and changes nothing in the tree. Preview with --dry-run, run repair-primary again without --dry-run to save the repair, then resume with reconcile apply."

const reconcileRepairPrimaryExample = "  grmps reconcile repair-primary plan.json --step 3 --dry-run\n  grmps reconcile repair-primary plan.json --step 3\n  grmps reconcile apply plan.json --progress"

func (a *app) reconcileRepairPrimaryCommand() *cobra.Command {
	var options reconcilePrimaryRepairOptions
	repair := savedArgument(&cobra.Command{
		Use:     "repair-primary PLAN --step N",
		Short:   "Restore a pending person's chosen birth and death events in a plan",
		Long:    reconcileRepairPrimaryHelp,
		Example: reconcileRepairPrimaryExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return writeThen(a, cmd, func(ctx context.Context, runtime write.Runtime) (reconcile.PrimaryRepair, error) {
				return reconcile.RepairPrimary(ctx, runtime, args[0], options.step, options.dryRun)
			}, func(value reconcile.PrimaryRepair) error { return a.outputValue(cmd, value) })
		},
	}, completeFile)
	positiveIntFlag(repair, &options.step, "step", 0, "Pending person update number (1-based)")
	requireFlags(repair, "step")
	attachReviewFlags(repair, previewOnly, &options.dryRun, nil, "Verify live state and preview without changing the plan")
	return repair
}

const reconcileApplyHelp = `Verifies each write and saves progress so the same file resumes after an interruption. Media uploads run first and merges last. Apply rechecks fresh merge reviews and verifies interrupted merges. Limits can only tighten and oversized plans are refused before writing. Preview the remaining work with --dry-run. Confirm that preview with --expect, required through MCP. With --timings, HTTP times sum individual attempts and may overlap. Workflow phases include nested work. Creation counts cover typed submissions, including singletons, and exclude media uploads.`

const reconcileApplyExample = "  grmps reconcile apply plan.json --progress"

func (a *app) reconcileApplyCommand() *cobra.Command {
	var options reconcile.Options
	apply := savedArgument(&cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "apply PLAN",
		Short:       "Run or resume a saved plan, verifying and saving each completed record",
		Long:        reconcileApplyHelp,
		Example:     reconcileApplyExample,
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Limits = a.limits
			options.ScopePlan = a.env.Scope.scopeImportPlan
			runtime := write.Runtime{}
			if !options.DryRun {
				var err error
				if runtime, err = a.runtime(cmd, a.connection(a.effectiveTimeout(cmd, 2*time.Minute))); err != nil {
					return err
				}
			}
			options.Full = a.raw
			result, err := reconcile.Run(cmd.Context(), runtime, args[0], options)
			if options.DryRun || err != nil {
				return a.outputPartial(cmd, result.Value, err)
			}
			return a.outputWrite(cmd, result)
		},
	}, completeFile)
	policy := expectOptional
	if a.env.Scope.Remote {
		policy = expectRequired
	}
	attachReviewFlags(apply, policy, &options.DryRun, &options.Expect, "Inspect remaining planned writes without contacting the server")
	pathFlag(apply, apply.Flags(), &options.StagingDirectory, "staging-dir", "Directory for immutable media snapshots (default: system temporary directory)", completeDirectory, pathSave)
	batchSizeFlag(apply, &options.BatchSize, 10, "Create up to this many consecutive records per transaction (1-100); updates stay sequential")
	apply.Flags().BoolVar(&a.timings, "timings", false, "Report elapsed time, workflow phases and HTTP attempts by operation as one JSON line on stderr")
	checkPlanLimits(apply)
	return apply
}

const reconcileCheckHelp = "Reports whether steps, original files and referenced records are as expected. Merges wait until earlier writes finish. A verified change waiting to be saved as completed is applied. Resume with reconcile apply. An interrupted merge whose result cannot be verified is uncertain. Conflicts and uncertain merges exit nonzero."

const reconcileCheckExample = "  grmps reconcile check plan.json"

func (a *app) reconcileCheckCommand() *cobra.Command {
	return pathArgument(&cobra.Command{
		Use:     "check PLAN",
		Short:   "Compare a saved plan with live records without writing",
		Long:    reconcileCheckHelp,
		Example: reconcileCheckExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			plan, err := reconcile.Load(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := a.env.Scope.scopeImportPlan(&plan); err != nil {
				return err
			}
			return a.runPartial(cmd, a.timeout, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				value, conflicts, checkErr := reconcile.Check(ctx, client, plan)
				value.Plan = args[0]
				return value, errors.Join(append(conflicts, checkErr)...)
			})
		},
	}, 0, completeFile)
}

const reconcileRecoverMediaHelp = "Use only after finding on the server the media record that an interrupted upload created; identical file contents alone do not prove it is the same record. The file is checked and the handle saved without uploading again."

const reconcileRecoverMediaExample = "  grmps reconcile recover-media plan.json PLACEHOLDER O0042"

func (a *app) reconcileRecoverMediaCommand() *cobra.Command {
	return savedArgument(&cobra.Command{
		Use:     "recover-media PLAN PLACEHOLDER MEDIA_ID|HANDLE",
		Short:   "Link an uncertain upload in a plan to the media record it created",
		Long:    reconcileRecoverMediaHelp,
		Example: reconcileRecoverMediaExample,
		Args:    cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			return writeThen(a, cmd, func(ctx context.Context, runtime write.Runtime) (planmodel.Reconciliation, error) {
				return reconcile.RecoverMedia(ctx, runtime, args[0], args[1], args[2])
			}, func(plan planmodel.Reconciliation) error { return a.outputValue(cmd, reconcile.Details(plan, args[0])) })
		},
	}, completeFile)
}

// runReconcilePrepare returns the new plan's preview, or a preview marked not ready when the plan exceeds its limits; nil means nothing to print.
func runReconcilePrepare(ctx context.Context, client *gramps.Client, prepare func(context.Context, *gramps.Client) (planmodel.Reconciliation, error), output string, limits planmodel.PlanLimits) (*reconcile.ApplyPreview, error) {
	plan, err := prepare(ctx, client)
	if err != nil {
		return nil, err
	}
	limitErr := reconcile.SetLimits(&plan, limits)
	preview, err := reconcile.Preview(plan)
	if err != nil {
		return nil, err
	}
	if limitErr != nil {
		preview.NotReady()
		return &preview, limitErr
	}
	if err := reconcile.Create(output, plan); err != nil {
		return nil, err
	}
	preview.Plan = output
	return &preview, nil
}

// reconcileStatus adds the write-lock state to a plan's saved status.
type reconcileStatus struct {
	reconcile.SavedStatus
	WriteLock lock.Status `json:"write_lock"`
	Plan      string      `json:"plan"`
}

func (r reconcileStatus) RenderText(p *output.Layout) {
	p.Fields(output.Field("Plan", r.Plan))
	p.Document(r.SavedStatus)
	p.Document(r.WriteLock)
}

func runReconcileStatus(ctx context.Context, path, lockPath string) (reconcileStatus, error) {
	if err := ctx.Err(); err != nil {
		return reconcileStatus{}, err
	}
	plan, err := reconcile.Load(ctx, path)
	if err != nil {
		return reconcileStatus{}, err
	}
	writeLock, err := lock.Inspect(lockPath)
	if err != nil {
		return reconcileStatus{}, err
	}
	if err := ctx.Err(); err != nil {
		return reconcileStatus{}, err
	}
	return reconcileStatus{SavedStatus: reconcile.Status(plan), WriteLock: writeLock, Plan: path}, nil
}
