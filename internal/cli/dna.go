package cli

import (
	"context"
	"io"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

const dnaHelp = "Match segments are stored as DNA associations between people, with the segment table in a note; Y-DNA results are a person attribute that Gramps Web analyzes. Edits cite a citation. Match edits report how Gramps Web parses the segment table; Y-DNA edits check every SNP item and report the analysis afterwards."

const dnaParseExample = "  grmps dna parse --input @segments.csv --strict"

const dnaParseHelp = "Reads the table from --input and shows the segments Gramps Web parses from it, with the non-blank rows it skips, segments whose start, end or centimorgans read as 0 (a value it cannot read) and rows with more fields than the header. Values read with the wrong separator, such as a position of 12.5 read as 125 or 1,234 centimorgans read as 1.234, cannot be detected. Rows too short for the header's chromosome, start, end and centimorgan columns are refused before the request, because Gramps Web fails on them. --strict fails on any finding."

var dnaReadHelp = map[string]string{
	"matches": "Shows the Gramps Web analysis of the person's DNA associations, with links to the association notes and citation notes it reads; person_ref_idx identifies each association. --raw adds the stored text.",
	"ydna":    "Shows the Gramps Web Y-DNA analysis, which uses the server's YFull tree version. An empty result does not distinguish missing attributes from an unresolved assignment. --raw adds the stored SNP text. The haplogroup depends on the server being able to reach YFull data.",
}

func dnaReadExample(mode string) string {
	return "  grmps dna " + mode + " I0001"
}

func (a *app) dnaCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "dna",
		Short: "Read and edit DNA matches and Y-DNA results",
		Long:  dnaHelp,
	}
	var input string
	var strict bool
	parse := &cobra.Command{
		Use:     "parse",
		Short:   "Check a DNA segment table without changing records",
		Example: dnaParseExample,
		Long:    dnaParseHelp,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			data, err := readInput(cmd, input)
			if err != nil {
				return err
			}
			structure := endpoint.CheckDNAStructure(string(data))
			if err := structure.Err(); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				native, err := endpoint.DNAParse(ctx, client, string(data))
				if err != nil {
					return nil, err
				}
				analysis := endpoint.AnalyzeDNA(structure, native)
				if strict {
					if err := analysis.Err(); err != nil {
						return nil, err
					}
				}
				if a.raw {
					return resource.Objects(native), nil
				}
				return dnaParsed{Segments: native, Count: len(native), Analysis: analysis}, nil
			})
		},
	}
	inputFlag(parse, &input, "input", "Raw match data (literal, @FILE or @-)")
	requireFlags(parse, "input")
	parse.Flags().BoolVar(&strict, "strict", false, "Fail on skipped rows, values read as 0, rows longer than the header or a table without segments")
	group.AddCommand(parse)
	for _, mode := range []string{"matches", "ydna"} {
		options := endpoint.DNAOptions{}
		cmd := &cobra.Command{
			Use:     mode + " ID|HANDLE",
			Short:   map[string]string{"matches": "Show a person's DNA matches and their segments", "ydna": "Show a person's Y-DNA results and haplogroup"}[mode],
			Example: dnaReadExample(mode),
			Args:    cobra.ExactArgs(1),
			Long:    dnaReadHelp[mode],
			RunE: func(cmd *cobra.Command, args []string) error {
				if err := options.Validate(mode); err != nil {
					return fault.InvalidInput(err)
				}
				return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
					result, native, err := endpoint.DNAData(ctx, client, args[0], mode, options)
					if a.raw {
						return native, err
					}
					return result, err
				})
			},
		}
		cmd.Flags().StringVar(&options.Locale, "locale", "", "Translation code (2–5 characters)")
		cmd.Flags().BoolVar(&options.IncludeRaw, "raw", false, "Include the stored note and SNP text")
		if mode == "matches" {
			countLimitFlag(cmd, &options.Limit, "Maximum matches displayed in summary (0 means all)")
		}
		group.AddCommand(cmd)
	}
	for _, action := range []string{"add", "edit", "remove"} {
		group.AddCommand(a.dnaMatchCommand(action))
	}
	group.AddCommand(a.ydnaCommand(false), a.ydnaCommand(true))
	return group
}

const dnaReviewHelp = " Preview with --dry-run, then optionally confirm with --expect REVIEW_HASH."

var dnaMatchHelp = map[string]string{
	"add":    "Record a match from PERSON to MATCH, citing a new citation of --source or an existing --citation. --segments saves the segment table in a new note, or --note uses an existing one; the table is refused when Gramps Web would read no segments from it or fail on its rows. The preview and result report the table analysis dna parse shows and every note the match analysis reads, including the notes of a shared citation." + dnaReviewHelp,
	"edit":   "Change one match from PERSON to MATCH, chosen with --association-index when there are several. --note with --segments replaces that note's table, which needs a citation on the match; --citation or --source adds a citation and --private sets privacy. The preview and result report the table analysis and every note the match analysis reads." + dnaReviewHelp,
	"remove": "Remove one match from PERSON to MATCH, chosen with --association-index when there are several. Its notes and citations are kept." + dnaReviewHelp,
}

var dnaMatchExamples = map[string]string{
	"add":    "  grmps dna add-match I0001 I0002 --segments @segments.csv --source S0001 --page \"Match list, 2024\" --dry-run",
	"edit":   "  grmps dna edit-match I0001 I0002 --note N0001 --segments @segments.csv --dry-run",
	"remove": "  grmps dna remove-match I0001 I0002 --association-index 1 --dry-run",
}

func (a *app) dnaMatchCommand(action string) *cobra.Command {
	options := write.DNAMatchOptions{Action: action, AssociationIndex: -1}
	var segments string
	var private bool
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         action + "-match PERSON MATCH",
		Short:       commandAction(action) + " a DNA match between two people",
		Long:        dnaMatchHelp[action],
		Example:     dnaMatchExamples[action],
		Args:        cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Person, options.Match = args[0], args[1]
			if cmd.Flags().Changed("segments") {
				body, err := readInput(cmd, segments)
				if err != nil {
					return err
				}
				text := string(body)
				options.Segments = &text
			}
			if cmd.Flags().Changed("private") {
				options.Private = &private
			}
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				result, err := runtime.DNAMatch(ctx, options)
				if err != nil {
					return write.Result{}, err
				}
				return dnaWriteValue(result), nil
			})
		},
	}
	if action != "add" {
		cmd.Flags().IntVar(&options.AssociationIndex, "association-index", -1, "Index of the DNA association among the person's associations")
	}
	if action != "remove" {
		cmd.Flags().StringVar(&segments, "segments", "", "Raw segment table (literal, @FILE or @-)")
		cmd.Flags().StringVar(&options.Note, "note", "", "Existing note ID or handle holding (add) or receiving (edit) the segment table")
		dnaProvenanceFlags(cmd, &options.Provenance, &private)
	}
	attachReviewFlags(cmd, expectOptional, &options.DryRun, &options.Expect, "Preview validation and record changes without writing")
	return cmd
}

func dnaProvenanceFlags(cmd *cobra.Command, provenance *write.DNAProvenance, private *bool) {
	cmd.Flags().StringVar(&provenance.Citation, "citation", "", "Existing citation ID or handle to cite")
	cmd.Flags().StringVar(&provenance.Source, "source", "", "Source ID or handle for a new citation")
	cmd.Flags().StringVar(&provenance.Page, "page", "", "Page or locator of the new citation")
	cmd.Flags().BoolVar(private, "private", false, "Set privacy of the association or attribute and of records created with it")
}

const ydnaSetHelp = "--snps takes a comma-separated list of SNP names each followed by + or -. The result cites a new citation of --source, or an existing --citation. Replacing an existing result needs --attribute-index." + dnaReviewHelp

const ydnaSetExample = "  grmps dna set-ydna I0001 --snps 'M269+, L21+, U106-' --source S0001 --dry-run"

const ydnaClearHelp = "Choose the result with --attribute-index when there are several; its citations are kept." + dnaReviewHelp

const ydnaClearExample = "  grmps dna clear-ydna I0001 --dry-run"

func (a *app) ydnaCommand(clear bool) *cobra.Command {
	options := write.YDNAOptions{Clear: clear, AttributeIndex: -1}
	var snps string
	var private bool
	cmd := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "set-ydna PERSON",
		Short:       "Set a person's Y-DNA SNP results",
		Long:        ydnaSetHelp,
		Example:     ydnaSetExample,
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Person = args[0]
			if cmd.Flags().Changed("snps") {
				body, err := readInput(cmd, snps)
				if err != nil {
					return err
				}
				options.SNPs = string(body)
			}
			if cmd.Flags().Changed("private") {
				options.Private = &private
			}
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				result, err := runtime.YDNA(ctx, options)
				if err != nil {
					return write.Result{}, err
				}
				return dnaWriteValue(result), nil
			})
		},
	}
	if clear {
		cmd.Use, cmd.Short, cmd.Example = "clear-ydna PERSON", "Remove a person's Y-DNA result", ydnaClearExample
		cmd.Long = ydnaClearHelp
	} else {
		cmd.Flags().StringVar(&snps, "snps", "", "SNP results (literal, @FILE or @-)")
		dnaProvenanceFlags(cmd, &options.Provenance, &private)
	}
	cmd.Flags().IntVar(&options.AttributeIndex, "attribute-index", -1, "Index of the Y-DNA attribute among the person's attributes")
	attachReviewFlags(cmd, expectOptional, &options.DryRun, &options.Expect, "Preview validation and record changes without writing")
	return cmd
}

// dnaWriteValue reports validation with a preview or the person write, and
// the native analysis read after execution, or why that read failed.
func dnaWriteValue(result write.DNAResult) write.Result {
	value := dnaValue{Validation: result.Validation, Native: result.Native, NativeError: result.NativeError}
	if preview, ok := result.Preview.(write.StepsPreview); ok {
		return write.Result{Value: dnaPreview{dnaValue: value, StepsPreview: preview}}
	}
	return write.Result{Value: dnaReceipt{dnaValue: value, mutationSummary: changedFields(result.MutationResult)},
		Record: result.Raw(), Outcome: result.Outcome, Diff: result.Diff}
}

// dnaParsed is the server's reading of a segment table and grmps's analysis of the rows it kept.
type dnaParsed struct {
	Segments []resource.Object    `json:"segments"`
	Count    int                  `json:"count"`
	Analysis endpoint.DNAAnalysis `json:"analysis"`
}

func (r dnaParsed) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(r.Analysis)
	endpoint.RenderDNASegments(p, r.Segments)
	return p.Err()
}

// dnaValue adds input validation and the native analysis to a DNA write's preview or summary.
type dnaValue struct {
	Validation  output.Text     `json:"validation"`
	Native      resource.Object `json:"native,omitzero"`
	NativeError string          `json:"native_error,omitempty"`
}

func (r dnaValue) renderText(p *output.Layout) {
	if r.Validation != nil {
		p.Document(r.Validation)
	}
	if len(r.Native) > 0 {
		p.Document(endpoint.YDNAResultText(r.Native))
	}
	p.Fields(output.Field("Native analysis error", r.NativeError))
}

type dnaPreview struct {
	dnaValue
	write.StepsPreview
}

func (v dnaPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(v.StepsPreview)
	v.renderText(p)
	return p.Err()
}

type dnaReceipt struct {
	dnaValue
	mutationSummary
}

func (r dnaReceipt) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(r.mutationSummary)
	r.renderText(p)
	return p.Err()
}
