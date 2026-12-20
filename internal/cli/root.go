package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/connect"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gazetteer"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type app struct {
	env               Environment
	version           string
	serverURL         string
	configPath        string
	account           string
	timeout           time.Duration
	deadline          time.Duration
	lockTimeout       time.Duration
	started           time.Time
	cancel            context.CancelFunc
	pretty            bool
	raw               bool
	result            string
	jqRaw, jqExit     bool
	jq                string
	format            string
	terminal          bool
	formatter         *output.Formatter
	commandArgs       []string
	applyFlags        []output.Flag
	errorFormat       string
	verbose, progress bool
	timings           bool
	reporter          *diagnostics
	notices           io.Writer
	save              string
	saved             *savedOutput
	limits            planmodel.PlanLimits
}

// Environment is the process context Run reads besides its arguments and
// streams, so callers and tests can supply it explicitly.
type Environment struct {
	// Getenv returns an environment variable, or "" when it is unset.
	Getenv func(string) string
	// ConfigDir is the OS configuration directory; GRAMPS_CONFIG_DIR overrides it.
	ConfigDir string
	// CGNDBURL is the Canadian Geographical Names Database web service.
	CGNDBURL string
	// Scope narrows what the run may do; the zero value allows everything.
	Scope Scope
	// TokenVersions shares the server versions GRAMPS_TOKEN sessions read
	// among the runs given it, such as grmps mcp's tool calls; Run makes one
	// for itself when it is nil.
	TokenVersions *gramps.VersionCache
}

// ProcessEnvironment is this process's environment, OS configuration
// directory and the public CGNDB service.
func ProcessEnvironment() Environment {
	dir, _ := os.UserConfigDir()
	return Environment{Getenv: os.Getenv, ConfigDir: dir, CGNDBURL: gazetteer.CGNDBURL}
}

func (a *app) getenv(key string) string {
	if a.env.Getenv == nil {
		return ""
	}
	return a.env.Getenv(key)
}

// errorFormats are the --error-format choices, also read before parsing.
var errorFormats = []string{"text", "json"}

// noGlobalFlagsAnnotation marks a command that refuses every global flag and
// leaves them out of its help; its value is the advice the refusal gives.
const noGlobalFlagsAnnotation = "grmps-no-global-flags"

// checkGlobalFlags rejects invalid global flag values before any command runs.
func (a *app) checkGlobalFlags(cmd *cobra.Command, args []string) error {
	if advice, refuses := cmd.Annotations[noGlobalFlagsAnnotation]; refuses {
		var global []string
		cmd.Flags().Visit(func(flag *pflag.Flag) {
			if cmd.Root().PersistentFlags().Lookup(flag.Name) != nil {
				global = append(global, "--"+flag.Name)
			}
		})
		if len(global) > 0 {
			return fault.InvalidInput(fmt.Errorf("%s takes no global flags (%s); %s", cmd.Name(), strings.Join(global, ", "), advice))
		}
	}
	a.raw = a.result == "record"
	if a.result == "diff" && (cmd.Annotations["write"] != "true" || cmd.Name() == "api" && len(args) == 2 && gramps.ReadOperation(args[0], args[1])) {
		return fault.InvalidInput(errors.New("--result diff requires a write command; use --dry-run to review planned changes"))
	}
	if a.deadline < 0 {
		return fault.InvalidInput(errors.New("--deadline cannot be negative (0 disables the command deadline)"))
	}
	if a.lockTimeout < 0 {
		return fault.InvalidInput(errors.New("--lock-timeout cannot be negative (0 fails immediately if a required lock is busy)"))
	}
	if cmd.Flags().Changed("jq") && a.jq == "" {
		return fault.InvalidInput(errors.New("--jq needs a filter"))
	}
	return nil
}

// Execute runs the command line and explains common failures.
func Execute(ctx context.Context, version string) error {
	return Run(ctx, version, os.Args[1:], Streams{}, ProcessEnvironment())
}

// New creates a fresh command tree, keeping flags independent across runs.
func New(version string) *cobra.Command {
	return (&app{}).command(version)
}

const rootStatusExample = "  grmps status"

func (a *app) command(version string) *cobra.Command {
	a.version = version
	a.started = time.Now()
	root := &cobra.Command{
		Use:           "grmps",
		Short:         "Work with a Gramps Web family tree from the terminal",
		Version:       version,
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if err := a.checkGlobalFlags(cmd, args); err != nil {
				return err
			}
			if err := a.checkRemote(cmd, args); err != nil {
				return err
			}
			if err := a.resolveLimits(cmd); err != nil {
				return err
			}
			if err := a.startSave(cmd); err != nil {
				return err
			}
			a.terminal = isTerminal(cmd.OutOrStdout())
			formatter, err := output.New(a.outputOptions(cmd))
			if err != nil {
				return fault.InvalidInput(err)
			}
			a.formatter = formatter
			if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun && formatter.UsesText() && !a.env.Scope.Remote {
				a.commandArgs, a.applyFlags = args, replayFlags(cmd)
			}
			a.notices = a.diagnosticWriter(cmd)
			if a.deadline > 0 {
				var ctx context.Context
				ctx, a.cancel = context.WithDeadline(cmd.Context(), a.started.Add(a.deadline))
				cmd.SetContext(ctx)
			}
			if a.verbose || a.progress || a.timings {
				a.reporter = &diagnostics{out: cmd.ErrOrStderr(), json: a.errorFormat == "json", verbose: a.verbose, progress: a.progress, timings: a.timings, started: time.Now()}
				cmd.SetContext(observe.With(cmd.Context(), a.reporter.event))
			}
			return nil
		},
	}
	root.AddCommand(completionCommand())
	root.PersistentFlags().StringVar(&a.serverURL, "url", "", "Gramps Web URL (or GRAMPS_URL; otherwise saved login)")
	completedString(root, root.PersistentFlags(), &a.configPath, "config", "Session file (or GRAMPS_CONFIG; otherwise GRAMPS_CONFIG_DIR or OS config directory)", completeFile)
	root.PersistentFlags().StringVar(&a.account, "account", "", "Named account session (or GRAMPS_ACCOUNT), e.g. research or archive")
	for _, session := range []string{"url", "config", "account"} {
		fixedFlag(root.PersistentFlags(), session)
	}
	root.MarkFlagsMutuallyExclusive("account", "config")
	positiveDurationFlag(root.PersistentFlags(), &a.timeout, "timeout", 30*time.Second, "Timeout for each HTTP request, or for each stall of a streamed transfer")
	root.PersistentFlags().DurationVar(&a.deadline, "deadline", 0, "Deadline for the whole command, including requests, waits and execution (0 disables)")
	root.PersistentFlags().DurationVar(&a.lockTimeout, "lock-timeout", lock.DefaultTimeout, "How long to wait for another local grmps write or login to finish (0 fails at once if busy)")
	root.PersistentFlags().BoolVar(&a.pretty, "pretty", false, "Indent JSON output for reading")
	enumVar(root, root.PersistentFlags(), &a.result, "result", "summary", "What to print; diff adds a write's changed fields and record prints full stored records", []string{"summary", "diff", "record"})
	root.PersistentFlags().BoolVarP(&a.jqRaw, "jq-raw-output", "r", false, "Print jq string results without JSON quoting (requires --jq)")
	root.PersistentFlags().BoolVarP(&a.jqExit, "jq-exit-status", "e", false, "Set the exit status from the last jq result; see grmps help output (requires --jq)")
	enumVar(root, root.PersistentFlags(), &a.format, "format", "auto", "Output format; auto is text on a terminal and JSON otherwise", []string{"auto", "json", "text"})
	root.PersistentFlags().StringVar(&a.jq, "jq", "", "Filter JSON output with a jq expression (streams one JSON value per result)")
	enumVar(root, root.PersistentFlags(), &a.errorFormat, "error-format", "text", "Error format on stderr; json adds the write outcome and recovery steps", errorFormats)
	root.PersistentFlags().BoolVarP(&a.verbose, "verbose", "v", false, "Report request timings and counts, cache activity and workflow phases on stderr, without credentials or bodies")
	root.PersistentFlags().BoolVar(&a.progress, "progress", false, "Report workflow progress on stderr (also included with --verbose)")
	a.limitFlags(root)
	pathFlag(root, root.PersistentFlags(), &a.save, "save", "Write standard output to a new private file, never overwriting, and print its path, size and SHA-256", completeFile, pathSave)
	root.AddCommand(a.schemaCommand(), a.querySchemaCommand(), a.authCommand(), a.searchCommand(), a.apiCommand(), a.backupCommand(), a.serverJobCommand(), a.taskCommand(), a.historyCommand(), a.importCommand(), a.reconcileCommand(), a.filtersCommand(), a.typesCommand(), a.collectionCommand(), a.reportCommand(), a.exportCommand(), a.treeCommand(), a.searchIndexCommand(), a.receiptCommand())
	for _, t := range resource.Types {
		root.AddCommand(a.resourceCommand(t))
	}
	root.AddCommand(a.usersCommand(), a.serverSettingsCommand(), a.permissionsCommand(), a.bookmarksCommand(), a.dnaCommand(), a.mapsCommand(), a.namesCommand(), a.anniversariesCommand(), a.syncCommand(), a.auditCommand())
	root.AddCommand(a.statisticsCommand(), a.researcherCommand(), a.capabilitiesCommand(), a.mcpCommand())
	var query []string
	status := &cobra.Command{
		Use:     "status",
		Aliases: []string{"metadata"},
		Short:   "Show the server versions and the active tree's details",
		Example: rootStatusExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			values, err := queryValues(query)
			if err != nil {
				return err
			}
			return a.serverStatus(cmd, values)
		},
	}
	status.Flags().StringArrayVarP(&query, "query", "q", nil, "API query parameter KEY=VALUE (repeatable)")
	root.AddCommand(status)
	root.AddCommand(helpTopics()...)
	a.writeResults(root)
	typeInputErrors(root)
	attachOfflineCompletion(root)
	configureHelp(root, a.env.Scope.Remote)
	restrict(root, a.env.Scope)
	return root
}

// writeResults exposes execution receipts even when a workflow stops partway.
// Failure receipts are never jq-filtered, so recovery data cannot disappear.
func (a *app) writeResults(cmd *cobra.Command) {
	if cmd.RunE != nil {
		cmd.RunE = a.withWriteResult(cmd.RunE)
	}
	for _, child := range cmd.Commands() {
		a.writeResults(child)
	}
}

func (a *app) withWriteResult(run func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if a.cancel != nil {
			defer a.cancel()
		}
		if err := cmd.Context().Err(); err != nil {
			return err
		}
		err := run(cmd, args)
		var execution *write.OutcomeError
		if errors.As(err, &execution) {
			if outErr := a.outputWriteOutcome(cmd, execution, err.Error()); outErr != nil {
				return combineOutputErrors(err, fmt.Errorf("cannot output write outcome: %w", outErr))
			}
		}
		return err
	}
}

func (a *app) outputWriteOutcome(cmd *cobra.Command, execution *write.OutcomeError, message string) error {
	formatter, err := output.New(output.Options{Pretty: a.pretty, Format: a.format, Terminal: a.terminal})
	if err != nil {
		return err
	}
	report := writeReport{Error: message, Outcome: execution.Result, Warnings: write.Warnings(execution.Diff...), Diff: execution.Diff, changes: execution.Diff}
	if retains(execution.Details) {
		report.Details = execution.Details
	}
	return formatter.Write(cmd.Context(), cmd.OutOrStdout(), report)
}

// connection selects the session and server from the global flags and
// environment, with notices and, under --verbose or --timings, request diagnostics.
func (a *app) connection(timeout time.Duration) connect.Options {
	options := connect.Options{
		Getenv: a.env.Getenv, ConfigDir: a.env.ConfigDir, Account: a.account, ConfigPath: a.configPath, URL: a.serverURL,
		Version: a.version, VerifiedVersion: schema.OpenAPIVersion, TokenVersions: a.env.TokenVersions, Timeout: timeout, LockTimeout: a.lockTimeout, Limits: a.limits, Diagnostics: a.notices,
	}
	if a.reporter != nil && (a.verbose || a.timings) {
		options.OnRequest = a.reporter.request
	}
	return options
}

// client opens the client for a read.
func (a *app) client(ctx context.Context, authenticated bool) (*gramps.Client, error) {
	options := a.connection(a.timeout)
	options.Anonymous = !authenticated
	return connect.Client(ctx, options)
}

// commandClient uses a command-specific request timeout unless --timeout is set.
func (a *app) commandClient(cmd *cobra.Command, defaultTimeout time.Duration) (*gramps.Client, error) {
	return connect.Client(cmd.Context(), a.connection(a.effectiveTimeout(cmd, defaultTimeout)))
}

func (a *app) effectiveTimeout(cmd *cobra.Command, defaultTimeout time.Duration) time.Duration {
	if cmd.Flag("timeout").Changed {
		return a.timeout
	}
	return defaultTimeout
}

func (a *app) get(cmd *cobra.Command, path string, query url.Values) error {
	client, err := a.client(cmd.Context(), true)
	if err != nil {
		return err
	}
	resp, err := client.Get(cmd.Context(), path, query)
	if err != nil {
		return err
	}
	if err := a.output(cmd, resp.Body); err != nil {
		return err
	}
	a.pageNotice(cmd, resp.Header, query)
	return nil
}

// pageNotice reports on stderr when one page does not hold every result, so
// readers do not mistake a truncated list for a complete one.
func (a *app) pageNotice(cmd *cobra.Command, header http.Header, query url.Values) {
	total, err := strconv.Atoi(header.Get("X-Total-Count"))
	if err != nil || total < 1 {
		return
	}
	page, err1 := strconv.Atoi(query.Get("page"))
	size, err2 := strconv.Atoi(query.Get("pagesize"))
	if err1 != nil || err2 != nil || page < 1 || size < 1 {
		return
	}
	first, last := (page-1)*size+1, min(page*size, total)
	// Pagination notices are best effort; the requested records have already been output.
	switch {
	case first > total:
		_, _ = fmt.Fprintf(a.diagnosticWriter(cmd), "Page %d is past the end: %d results in %d pages.\n", page, total, (total+size-1)/size)
	case last < total:
		_, _ = fmt.Fprintf(a.diagnosticWriter(cmd), "Showing %d-%d of %d; next: --page %d\n", first, last, total, page+1)
	}
}

func (a *app) output(cmd *cobra.Command, data []byte) error {
	return a.outputValue(cmd, output.NativeData(data))
}

// writeReport is a write's output: an error message when it failed, its outcome and the diff --result diff asks for, then the command's document under result or the failure's details under details.
type writeReport struct {
	Error string `json:"error,omitempty"`
	planmodel.Outcome
	Warnings []write.Warning        `json:"warnings,omitempty"`
	Diff     []planmodel.RecordDiff `json:"diff,omitzero"`
	Result   output.Text            `json:"result,omitzero"`
	Details  output.Text            `json:"details,omitzero"`
	changes  []planmodel.RecordDiff
}

// outputReceipt prints a document and retains the outcome if presentation fails.
func (a *app) outputReceipt(cmd *cobra.Command, value output.Text, outcome *planmodel.Outcome) error {
	if a.saved != nil && outcome != nil {
		a.saved.outcome = outcome
	}

	formatter := a.formatter
	if formatter == nil {
		var err error
		formatter, err = output.New(a.outputOptions(cmd))
		if err != nil {
			return err
		}
	}
	if formatter.UsesText() {
		value = a.withApplyCommand(cmd, value)
	}
	var unfiltered []byte
	if outcome == nil && a.jq != "" {
		data, err := output.JSON(value)
		if err != nil {
			return &outputError{Err: err}
		}
		unfiltered = data
		value = output.NativeData(data)
	}
	var err error
	if outcome != nil && a.jq != "" {
		// A failed jq evaluation must not leave half a successful write result on
		// stdout. The unfiltered receipt remains available in the final error.
		var result bytes.Buffer
		err = formatter.Write(cmd.Context(), &result, value)
		if err == nil || predicateStatus(err) != nil {
			if _, writeErr := cmd.OutOrStdout().Write(result.Bytes()); writeErr != nil {
				err = writeErr
			}
		}
	} else {
		err = formatter.Write(cmd.Context(), cmd.OutOrStdout(), value)
		if err == nil && outcome == nil && formatter.UsesText() {
			err = moreText(cmd, value)
		}
	}
	if len(unfiltered) != 0 && (err == nil || predicateStatus(err) != nil) {
		a.incompleteNotice(cmd, unfiltered)
	}
	if err != nil {
		return &outputError{Err: err, Result: outcome}
	}
	return nil
}

// incompleteNotice reports on stderr a read whose unfiltered result says it is
// incomplete, which a --jq filter can leave out.
func (a *app) incompleteNotice(cmd *cobra.Command, data []byte) {
	var head struct {
		Complete         *bool `json:"complete"`
		SectionsComplete *bool `json:"sections_complete"`
	}
	notice := ""
	switch {
	case jsoninput.Decode(data, &head) != nil:
	case head.Complete != nil && !*head.Complete:
		notice = output.Join(" ", "The unfiltered result reports complete: false, which --jq may hide.", more(cmd, data).String())
	case head.SectionsComplete != nil && !*head.SectionsComplete:
		notice = "The unfiltered result reports sections_complete: false, which --jq may hide; section_status names the partial sections."
	}
	if notice != "" {
		// Notices are best effort; the result has already been output.
		_, _ = fmt.Fprintln(a.diagnosticWriter(cmd), notice)
	}
}

// moreText follows a read's text view with how to read past the bounds that
// left it incomplete.
func moreText(cmd *cobra.Command, value output.Text) error {
	if !bounded(cmd) {
		return nil
	}
	data, err := output.JSON(value)
	if err != nil {
		return err
	}
	if hint := more(cmd, data).String(); hint != "" {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), hint)
	}
	return err
}

// bounded reports whether cmd is a read with a flag that bounds its result.
func bounded(cmd *cobra.Command) bool {
	if cmd.Annotations["write"] == "true" {
		return false
	}
	found := false
	cmd.Flags().VisitAll(func(flag *pflag.Flag) { found = found || flag.Annotations[boundAnnotation] != nil })
	return found
}

// more is how to read past the bounds that the read result data reports cut
// it short: each bound flag whose field is false, preferring a bound with its
// own field over those that report through complete, and the next page.
func more(cmd *cobra.Command, data []byte) output.More {
	var head map[string]json.RawMessage
	if !bounded(cmd) || jsoninput.Decode(data, &head) != nil {
		return output.More{}
	}
	var own, overall output.More
	cmd.Flags().VisitAll(func(flag *pflag.Flag) {
		bound := flag.Annotations[boundAnnotation]
		if len(bound) == 0 || string(head[bound[0]]) != "false" {
			return
		}
		hit := &own
		if bound[0] == "complete" {
			hit = &overall
		}
		hit.Raise, hit.Use = append(hit.Raise, "--"+flag.Name), append(hit.Use, bound[1:]...)
	})
	if own.Raise == nil {
		own = overall
	}
	if next := string(head["next_page"]); next != "" && next != "null" && cmd.Flags().Lookup("page") != nil {
		own.Use = append(own.Use, "--page "+next)
	}
	return own
}

func (a *app) outputValue(cmd *cobra.Command, value output.Text) error {
	return a.outputReceipt(cmd, value, nil)
}

// outputPartial outputs any result retained by a workflow, even one that
// failed, without hiding that workflow's error.
func (a *app) outputPartial(cmd *cobra.Command, value output.Text, err error) error {
	if !retains(value) {
		return err
	}
	return combineOutputErrors(err, a.outputValue(cmd, value))
}

// retains reports whether a workflow's value holds a document; a nil map,
// pointer or slice retains nothing.
func retains(value any) bool {
	switch kept := reflect.ValueOf(value); kept.Kind() {
	case reflect.Invalid:
		return false
	case reflect.Map, reflect.Pointer, reflect.Slice:
		return !kept.IsNil()
	}
	return true
}

// deliver gives fill no writer without an output, stdout for -, or a new
// private file. The file is claimed before fill starts any work, since some
// downloads can be fetched only once.
func deliver(output string, stdout io.Writer, fill func(io.Writer) error) error {
	switch output {
	case "":
		return fill(nil)
	case "-":
		if stdout == nil {
			return errors.New("raw stdout writer is required")
		}
		return fill(stdout)
	}
	return atomicfile.Claim(output, fill)
}

// checkRawStdout rejects JSON formatting for unchanged bytes written to stdout.
func (a *app) checkRawStdout(output string) error {
	if output == "-" && (a.pretty || a.jq != "" || a.format == "text" || a.jqRaw || a.jqExit) {
		return fault.InvalidInput(errors.New("raw stdout cannot use --pretty, --jq, jq output flags or --format text"))
	}
	return nil
}

// outputWrite prints the stored record with --result record when the write
// has one, and otherwise the value with any outcome added.
func (a *app) outputWrite(cmd *cobra.Command, result write.Result) error {
	var outcome *planmodel.Outcome
	if result.Outcome.Outcome != "" {
		outcome = &result.Outcome
	}
	if a.raw && result.Record != nil {
		return a.outputReceipt(cmd, result.Record, outcome)
	}
	if outcome == nil {
		return a.outputValue(cmd, result.Value)
	}
	report := writeReport{Outcome: *outcome, Warnings: write.Warnings(result.Diff...), changes: result.Diff}
	if retains(result.Value) {
		report.Result = result.Value
	}
	if a.result == "diff" {
		complete := result.Diff != nil && (outcome.DiffComplete == nil || *outcome.DiffComplete)
		report.DiffComplete, report.Diff = &complete, result.Diff
		if report.Diff == nil {
			report.Diff = []planmodel.RecordDiff{}
		}
	}
	return a.outputReceipt(cmd, report, outcome)
}

func (a *app) outputOptions(cmd *cobra.Command) output.Options {
	options := output.Options{Pretty: a.pretty, Query: a.jq, Format: a.format, Terminal: a.terminal, JQRawOutput: a.jqRaw, ExitStatus: a.jqExit}
	if a.raw || a.result == "diff" || projectedOutput(cmd) {
		options.TextStyle = output.DataText
	}
	return options
}

// projectedOutput recognizes explicit field selection, including native -q overrides.
func projectedOutput(cmd *cobra.Command) bool {
	if cmd.Flags().Changed("keys") || cmd.Flags().Changed("omit-keys") {
		return true
	}
	query, err := cmd.Flags().GetStringArray("query")
	if err != nil {
		return false
	}
	values, err := queryValues(query)
	return err == nil && (values.Has("keys") || values.Has("skipkeys"))
}

func commandAction(action string) string {
	if action == "" {
		return ""
	}
	return strings.ToUpper(action[:1]) + action[1:]
}
