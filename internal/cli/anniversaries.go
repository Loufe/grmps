package cli

import (
	"context"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/settings"
	"github.com/spf13/cobra"
)

const anniversariesListHelp = `Without a date filter, today in the local --timezone is used. Choose another day with --on, --day or --month, or Gramps date masks and ranges with --dates; dates are compared after conversion to the Gregorian calendar. Years since each event are given only when its year is known. --type limits the result to event types such as Birth.`

const anniversariesListExample = "  grmps anniversaries list --timezone America/Toronto\n  grmps anniversaries list --day 02-29 --type Birth"

func (a *app) anniversariesCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "anniversaries",
		Short: "List anniversaries and export them as an iCalendar file",
	}
	options := endpoint.AnniversaryOptions{}
	query := &cobra.Command{
		Use:     "list",
		Short:   "List anniversaries for today or for chosen dates",
		Args:    cobra.NoArgs,
		Long:    anniversariesListHelp,
		Example: anniversariesListExample,
		RunE: func(cmd *cobra.Command, _ []string) error {
			selection, err := options.Selection(time.Now(), true)
			if err != nil {
				return fault.InvalidInput(err)
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				result, err := endpoint.AnniversaryQuery(ctx, client, options, selection)
				if err != nil {
					return nil, err
				}
				if a.raw {
					result.Anniversaries = nil
				} else {
					result.Records = nil
				}
				return result, nil
			})
		},
	}

	query.Flags().StringVar(&options.On, "on", "", "Recurring month/day of Gregorian YYYY-MM-DD")
	query.Flags().StringVar(&options.Day, "day", "", "Recurring Gregorian MM-DD, including 02-29")
	intRangeFlag(query.Flags(), &options.Month, "month", 0, 1, 12, "must be 1–12", "Recurring Gregorian month (1–12)")
	query.Flags().StringVar(&options.Dates, "dates", "", "Gramps Y/M/D wildcard mask or inclusive Y/M/D-Y/M/D range")
	query.MarkFlagsMutuallyExclusive("on", "day", "month", "dates")
	query.Flags().StringVar(&options.Timezone, "timezone", "", "IANA timezone for today’s date and default year counts (default: system local zone)")
	query.Flags().StringVar(&options.AsOf, "as-of", "", "Gregorian YYYY-MM-DD for year counts (default today, or --on)")
	query.Flags().StringArrayVar(&options.Types, "type", nil, "Canonical event type to include (repeatable OR)")
	query.Flags().StringVar(&options.Locale, "locale", "", "Translation code (2–5 characters)")
	countLimitFlag(query, &options.Limit, "Maximum matching events to read; 0 means all")
	group.AddCommand(query, a.anniversaryExportCommand(), a.calendarTokenCommand())
	return group
}

type anniversaryExportOptions struct {
	endpoint.AnniversaryExportOptions
	output, token, rules, personRules string
	dateFormat                        int
}

const anniversaryExportHelp = `Read the credential file saved by anniversaries token create with --token @FILE or @-; raw calendar tokens are refused, because only the file records which tree the feed reads. The server's calendar is written unchanged, one yearly recurring event per anniversary, as the token's owner may see it. By default it has only living people's Birth and Marriage events in primary roles; --type, --include-deceased and --all-roles widen it, while --anchor, --generations, --filter, --person-filter and their rules narrow it. --locale and --date-format set the text. Existing files are never overwritten.`

const anniversaryExportExample = "  grmps anniversaries export --token @calendar-token.json --output anniversaries.ics\n  grmps anniversaries export --token @calendar-token.json --type Birth --anchor I0001 --generations 2 --output births.ics"

func (a *app) anniversaryExportCommand() *cobra.Command {
	opts := anniversaryExportOptions{AnniversaryExportOptions: endpoint.AnniversaryExportOptions{Generations: 4}}
	cmd := &cobra.Command{
		Use:     "export",
		Short:   "Export anniversaries as a new iCalendar file",
		Args:    cobra.NoArgs,
		Long:    anniversaryExportHelp,
		Example: anniversaryExportExample,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkSecretArgument("token", opts.token); err != nil {
				return err
			}
			if err := opts.Validate(); err != nil {
				return fault.InvalidInput(err)
			}
			data, err := secretArgument(cmd.Context(), cmd.InOrStdin(), "token", opts.token)
			if err != nil {
				return err
			}
			opts.Credential = data
			if opts.Rules, err = feedRules(cmd, "rules", opts.rules); err != nil {
				return err
			}
			if opts.PersonRules, err = feedRules(cmd, "person-rules", opts.personRules); err != nil {
				return err
			}
			if cmd.Flags().Changed("date-format") {
				opts.DateFormat = &opts.dateFormat
			}
			if _, err := endpoint.ParseCalendarCredential(data); err != nil {
				return fault.InvalidInput(err)
			}
			return runDelivery(a, cmd, opts.output, a.timeout, func(ctx context.Context, client *gramps.Client, claim deliverFunc) (*endpoint.AnniversaryFeed, error) {
				return endpoint.AnniversaryExport(ctx, client, opts.AnniversaryExportOptions, claim)
			})
		},
	}

	cmd.Flags().StringArrayVar(&opts.Types, "type", nil, "Event type to include (repeatable), or all; default Birth and Marriage")
	cmd.Flags().StringVar(&opts.Anchor, "anchor", "", "Person ID or handle whose ancestors' and descendants' families to include")
	cmd.Flags().IntVar(&opts.Generations, "generations", 4, "Generations around --anchor (1–9)")
	cmd.Flags().BoolVar(&opts.IncludeDeceased, "include-deceased", false, "Include deceased people and death events (default living people only)")
	cmd.Flags().BoolVar(&opts.AllRoles, "all-roles", false, "Include secondary participant roles (default primary roles only)")
	cmd.Flags().StringVar(&opts.Filter, "filter", "", "Name of a saved Gramps event filter")
	inputFlag(cmd, &opts.rules, "rules", "Inline event filter object, @FILE or @-")
	cmd.Flags().StringVar(&opts.PersonFilter, "person-filter", "", "Name of a saved Gramps person filter")
	inputFlag(cmd, &opts.personRules, "person-rules", "Inline person filter object, @FILE or @-")
	cmd.MarkFlagsMutuallyExclusive("filter", "rules")
	cmd.MarkFlagsMutuallyExclusive("person-filter", "person-rules")
	cmd.Flags().StringVar(&opts.Locale, "locale", "", "Translation code for calendar names and event text (1–5 characters)")
	cmd.Flags().IntVar(&opts.dateFormat, "date-format", 0, "Gramps date format index for descriptions; 0 is YYYY-MM-DD")
	inputFlag(cmd, &opts.token, "token", "Private credential file saved by anniversaries token create as @FILE, or @- for standard input")
	requireFlags(cmd, "token")
	outputFlag(cmd, &opts.output, "New private calendar file, or - for calendar bytes on stdout")
	requireFlags(cmd, "output")
	return cmd
}

// calendarTokenStatus reports whether this account's calendar feed token is active, without revealing it.
type calendarTokenStatus struct {
	Scope  string `json:"scope"`
	Active bool   `json:"active"`
}

const calendarTokenStatusExample = "  grmps anniversaries token status"

var calendarTokenExamples = map[string]string{
	"create": "  grmps anniversaries token create --output calendar-token.json --dry-run\n  grmps anniversaries token create --output calendar-token.json --expect REVIEW_HASH",
	"revoke": "  grmps anniversaries token revoke --dry-run",
}

func (a *app) calendarTokenCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "token",
		Short: "Manage this account's anniversary calendar feed token",
	}
	group.AddCommand(&cobra.Command{
		Use:     "status",
		Short:   "Show whether the feed token is active, without revealing it",
		Example: calendarTokenStatusExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				active, err := endpoint.CalendarTokenStatus(ctx, client)
				if err != nil {
					return nil, err
				}
				return calendarTokenStatus{Scope: "anniversaries_ics", Active: active}, nil
			})
		},
	})
	for _, action := range []string{"create", "revoke"} {
		var dryRun, rotate bool
		var expect, path string
		cmd := &cobra.Command{
			Use:         action,
			Short:       map[string]string{"create": "Create the calendar feed token and save it to a private file", "revoke": "Revoke the calendar feed token"}[action],
			Example:     calendarTokenExamples[action],
			Args:        cobra.NoArgs,
			Annotations: map[string]string{"write": "true"},
			Long:        calendarTokenHelp(action),
			RunE: func(cmd *cobra.Command, _ []string) error {
				options := settings.CalendarTokenOptions{Action: action, Rotate: rotate, DryRun: dryRun, Expect: expect, Output: path}
				if err := options.Validate(); err != nil {
					return fault.InvalidInput(err)
				}
				return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
					return settings.CalendarToken(ctx, runtime, options)
				})
			},
		}
		attachReviewFlags(cmd, expectRequired, &dryRun, &expect, "Preview the token change without writing")
		if action == "create" {
			savedFileFlag(cmd, &path, "output", "New private bound credential JSON file; stdout is refused")
			requireFlags(cmd, "output")
			cmd.Flags().BoolVar(&rotate, "rotate", false, "Explicitly invalidate an existing active calendar token")
		}
		group.AddCommand(cmd)
	}
	return group
}

func calendarTokenHelp(action string) string {
	text := "Preview with --dry-run, then confirm with --expect REVIEW_HASH."
	if action == "create" {
		return text + " The token is shown only once, so it is saved to a new private --output file. Replacing an active token needs --rotate and breaks existing calendar subscriptions."
	}
	return text + " Existing calendar subscriptions stop working."
}

// feedRules reads one inline filter flag, when given, as the encoded JSON the feed takes.
func feedRules(cmd *cobra.Command, flag, value string) (string, error) {
	if !cmd.Flags().Changed(flag) {
		return "", nil
	}
	body, err := readInput(cmd, value)
	if err != nil {
		return "", err
	}
	inline, err := resource.FilterInput(body)
	if err != nil {
		return "", err
	}
	return resource.EncodeText(inline)
}
