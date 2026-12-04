package cli

import (
	"context"
	"errors"
	"io/fs"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/audit/repair"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

type auditRunOptions struct {
	audit.AuditOptions
	AcceptedFile string
}

func (options *auditRunOptions) expand(cmd *cobra.Command) error {
	if err := expandAuditScope(cmd, &options.AuditOptions); err != nil {
		return err
	}
	if options.AcceptedFile != "" {
		file, err := readAuditAcceptance(cmd.Context(), options.AcceptedFile, false)
		if err != nil {
			return err
		}
		options.Accepted = &file
	}
	return options.Validate()
}

type auditAcceptOptions struct {
	audit.AuditOptions
	File   string
	Reason string
}

func auditSelectionFlags(cmd *cobra.Command, options *audit.AuditOptions) {
	cmd.Flags().StringArrayVar(&options.Subjects, "subject", nil, "Inspect person|family|event|citation|source|media|note:ID, or @FILE/@- listing them (repeatable)")
	cmd.Flags().StringArrayVar(&options.Sources, "source", nil, "Inspect a source and its citations by ID or handle, or @FILE/@- listing them (repeatable)")
	cmd.Flags().BoolVar(&options.All, "all", false, "Inspect every evidence record you can see")
}

func auditScopeFlags(cmd *cobra.Command, options *audit.AuditOptions) {
	auditSelectionFlags(cmd, options)
	cmd.Flags().StringSliceVar(&options.Rules, "rule", nil, "Select only these rule IDs (comma-separated/repeatable)")
	registerCompletion(cmd, "rule", completeEnum(audit.AuditRuleIDs(), true))
}

// expandAuditScope reads @FILE/@- scope lists before validation.
func expandAuditScope(cmd *cobra.Command, options *audit.AuditOptions) error {
	var err error
	if options.Subjects, err = expandReferences(cmd, options.Subjects); err != nil {
		return err
	}
	options.Sources, err = expandReferences(cmd, options.Sources)
	return err
}

const auditRulesHelp = "Lists each rule's ID, kind, description and suggested next step without contacting the server. media-transcription-review, media-metadata-review, citation-locator-generic, citation-image-reference and note-import-date recognize only the fixed wording, attribute names and URL forms listed under Recognized wording in docs/usage.md; other wording is not recognized."

const auditRulesExample = "  grmps audit rules"

const auditRunHelp = `Choose --all, or repeat --subject TYPE:ID and --source SOURCE; both also accept @FILE or @- lists. Each finding names the records, the problem, its class where a rule has several, and a next step. Findings are suggestions to check, not proof of an error or permission to change records. A transcription marked as checked is taken at its word, and external URLs and stored files are not checked (see media missing). --accepted hides findings recorded with audit accept until their records change; with --all it also lists accepted entries whose finding no longer appears as acceptance.stale. Nothing is written.`

const auditRunExample = "  grmps audit run --all --summary\n  grmps audit run --subject person:I0001 --accepted audit-accepted.json\n  grmps audit run --source S0001 --rule citation-locator-generic"

func (a *app) auditCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "audit",
		Short: "Find evidence gaps and duplicates, then record or repair findings",
	}
	rules := &cobra.Command{
		Use:     "rules",
		Short:   "List the audit rules and what each checks, offline",
		Long:    auditRulesHelp,
		Example: auditRulesExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.outputValue(cmd, audit.Rules())
		},
	}
	options := auditRunOptions{}
	run := &cobra.Command{
		Use:     "run",
		Short:   "Find evidence gaps and duplicate candidates in chosen records or the whole tree",
		Long:    auditRunHelp,
		Example: auditRunExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := options.expand(cmd); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return audit.NewReader(client).Evidence(ctx, options.AuditOptions)
			})
		},
	}
	auditScopeFlags(run, &options.AuditOptions)
	countLimitFlag(run, &options.Limit, "Maximum returned findings; 0 returns all, with complete read-scope metadata")
	run.Flags().BoolVar(&options.Summary, "summary", false, "Omit findings; keep totals, rule and class counts, coverage and scope metadata")
	fileFlag(run, &options.AcceptedFile, "accepted", "Hide findings recorded in this audit accept file while their records are unchanged")
	run.Flags().BoolVar(&options.ShowAccepted, "show-accepted", false, "Return accepted findings too, marked with their recorded reason (requires --accepted)")
	root.AddCommand(rules, run, a.auditAcceptCommand(), a.auditTaskCommand(), a.auditRepairCommand())
	root.AddCommand(terminalOnly(a.auditPlanLocatorsCommand()), terminalOnly(a.auditPlanDuplicatesCommand()), a.auditPlanImportDatesCommand(), a.auditDiffCommand())
	return root
}

const auditFindingSelectionHelp = `Repeat the --all, --subject, --source and --rule selection that reported the findings; findings from people review come from --subject person:ID. The audit runs again and refuses findings it no longer reports. Preview with --dry-run, then confirm with --expect REVIEW_HASH.`

const auditTaskExample = "  grmps audit task sha256:... --subject person:I0030 --dry-run\n  grmps audit task sha256:... --subject person:I0030 --text 'Check the parish register' --expect REVIEW_HASH"

const auditTaskHelp = auditFindingSelectionHelp + `

Check open tasks for the same question with tasks list and tasks show. The description lists findings, appends --text and links the records. The command extends an open task that already names a finding, extends the task chosen with --task, or creates a task.`

func (a *app) auditTaskCommand() *cobra.Command {
	options := repair.TaskOptions{}
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "task FINDING_ID...",
		Short:       "Record audit findings in a research task",
		Long:        auditTaskHelp,
		Example:     auditTaskExample,
		Args:        cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, ids []string) error {
			options.Findings.IDs = ids
			if err := expandAuditScope(cmd, &options.Findings.Scope); err != nil {
				return err
			}
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runMutationAs(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return repair.Task(ctx, runtime, options)
			}, createdTaskSummary)
		},
	}
	auditScopeFlags(cmd, &options.Findings.Scope)
	cmd.Flags().StringVar(&options.Task, "task", "", "Extend this task's only To Do description instead of finding or creating one")
	cmd.Flags().StringVar(&options.Title, "title", "", "Task title; defaults to the rules and records")
	cmd.Flags().StringVar(&options.Text, "text", "", "Next step, appended to the description")
	enumFlag(cmd, &options.Priority, "priority", "", "Priority (new tasks default to medium)", resource.TaskPriorities())
	attachReviewFlags(cmd, expectRequired, &options.DryRun, &options.Expect, "Preview the task changes and their review_hash without writing")
	return cmd
}

const auditRepairExample = "  grmps audit repair sha256:... --subject event:E0012 --place P0003 --citation C0040 --dry-run\n  grmps audit repair sha256:... --subject media:O0007 --original-filename scan-0042.jpg --expect REVIEW_HASH"

const auditRepairHelp = auditFindingSelectionHelp + `

person-alternate-name-redundant removes alternates whose information survives in the primary name. event-place-empty takes --place and the --citation that states it. media-metadata-review fills missing --date or --date-qualification, --original-filename and --provenance. Use the media's date for --date.`

func (a *app) auditRepairCommand() *cobra.Command {
	options := repair.Options{}
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "repair FINDING_ID",
		Short:       "Apply a reviewed repair to an audit finding",
		Long:        auditRepairHelp,
		Example:     auditRepairExample,
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, ids []string) error {
			options.Findings.IDs = ids
			if err := expandAuditScope(cmd, &options.Findings.Scope); err != nil {
				return err
			}
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runMutation(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return repair.Apply(ctx, runtime, options)
			})
		},
	}
	auditScopeFlags(cmd, &options.Findings.Scope)
	cmd.Flags().StringVar(&options.Place, "place", "", "event-place-empty: place ID or handle stated by the evidence")
	cmd.Flags().StringVar(&options.Citation, "citation", "", "event-place-empty: existing citation stating the place")
	cmd.Flags().StringVar(&options.Date, "date", "", "media-metadata-review: readable date of the media itself")
	cmd.Flags().StringVar(&options.DateQualification, "date-qualification", "", "media-metadata-review: Date qualification attribute, e.g. why the date is unknown")
	cmd.Flags().StringVar(&options.OriginalFilename, "original-filename", "", "media-metadata-review: Original filename attribute")
	cmd.Flags().StringVar(&options.Provenance, "provenance", "", "media-metadata-review: Provenance attribute")
	attachReviewFlags(cmd, expectRequired, &options.DryRun, &options.Expect, "Preview the repair and its review_hash without writing")
	return cmd
}

const auditAcceptHelp = `Accept a finding that is correct as it stands, such as a portrait without text. Findings of family-event-link-repeated cannot be accepted; they stay open until the redundant link is removed. Repeat the selection that reported the findings; each is recorded with your --reason and its records' current content hash, and audit run reports it again once one of those records changes. The file contains record IDs, handles, content hashes and your written reasons, which may include private research. Keep it in private storage or private version control.`

const auditAcceptExample = "  grmps audit accept --file audit-accepted.json --subject note:N0030 --reason 'Prior-research attribution identifies the report' sha256:..."

func (a *app) auditAcceptCommand() *cobra.Command {
	options := auditAcceptOptions{}
	cmd := &cobra.Command{
		Use:     "accept FINDING_ID...",
		Short:   "Mark audit findings as accepted in a local file",
		Long:    auditAcceptHelp,
		Example: auditAcceptExample,
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, ids []string) error {
			if err := expandAuditScope(cmd, &options.AuditOptions); err != nil {
				return err
			}
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return runAuditAccept(ctx, options, ids, audit.NewReader(client))
			})
		},
	}
	auditScopeFlags(cmd, &options.AuditOptions)
	savedFileFlag(cmd, &options.File, "file", "Accepted-findings JSON file to create or update")
	cmd.Flags().StringVar(&options.Reason, "reason", "", "Why the findings need no change")
	requireFlags(cmd, "file")
	requireFlags(cmd, "reason")
	return cmd
}

// runAuditAccept reads the existing file, rechecks the findings with a fresh
// audit of the scope and publishes the updated file.
func runAuditAccept(ctx context.Context, options auditAcceptOptions, ids []string, reader *audit.Reader) (audit.AcceptResult, error) {
	file, err := readAuditAcceptance(ctx, options.File, true)
	if err != nil {
		return audit.AcceptResult{}, err
	}
	recheck, err := reader.Recheck(ctx, options.AuditOptions, ids)
	if err != nil {
		return audit.AcceptResult{}, err
	}
	updated, summary, err := audit.AcceptAuditFindings(file, recheck, options.Reason)
	if err != nil {
		return audit.AcceptResult{}, err
	}
	data, err := updated.Encode()
	if err != nil {
		return audit.AcceptResult{}, err
	}
	if err := atomicfile.Replace(options.File, atomicfile.Bytes(data)); err != nil {
		return audit.AcceptResult{}, err
	}
	summary.File = options.File
	return summary, nil
}

// readAuditAcceptance loads a reviewed-finding file; a missing file is empty
// only when the caller is about to create it.
func readAuditAcceptance(ctx context.Context, path string, missingOK bool) (audit.AuditAcceptance, error) {
	data, err := fileinput.Read(ctx, path, fileinput.MaxBufferedInputBytes)
	if missingOK && errors.Is(err, fs.ErrNotExist) {
		return audit.AuditAcceptance{}, nil
	}
	if err != nil {
		return audit.AuditAcceptance{}, err
	}
	return audit.ParseAuditAcceptance(data)
}
