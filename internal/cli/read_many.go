package cli

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/research"
	"github.com/spf13/cobra"
)

type readManyOptions struct {
	research.Selection
	fields []string
	limit  int
}

// singleRead reports whether args name exactly one record directly. get and
// show return such a record unwrapped; several references or an @FILE list
// return a records envelope in input order.
func singleRead(args []string) bool {
	return len(args) == 1 && !strings.HasPrefix(args[0], "@")
}

// readManyHelp describes reading several records with get or show.
const readManyHelp = "Several references, or an @FILE list (see grmps help input), return the records in input order with completeness. Any missing record fails the whole read without partial output."

const getHelp = "Fetch complete stored records; one reference returns the record itself. " + readManyHelp

func getExample(t resource.Type) string {
	id := exampleID(t)
	return "  grmps " + t.Name + " get " + id + " --backlinks\n  grmps " + t.Name + " get " + id + " " + id[:len(id)-1] + "2\n  grmps " + t.Name + " get @ids.txt"
}

func (a *app) getCommand(t resource.Type) *cobra.Command {
	flags := readFlags{kind: t}
	var limit int
	cmd := &cobra.Command{
		Use:     "get ID|HANDLE|@FILE...",
		Short:   "Fetch " + t.Singular + " records by Gramps ID or handle",
		Long:    getHelp,
		Example: getExample(t),
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if singleRead(args) {
				return a.getOne(cmd, t, args[0], &flags)
			}
			for _, name := range []string{"query", "profile", "extend", "omit-keys"} {
				if cmd.Flags().Changed(name) {
					return fault.InvalidInput(fmt.Errorf("--%s needs a single record reference", name))
				}
			}
			if _, err := flags.values(cmd); err != nil {
				return err
			}
			refs, err := expandReferences(cmd, args)
			if err != nil {
				return err
			}
			options := readManyOptions{Selection: research.Selection{Kind: t, Refs: refs, Backlinks: flags.backlinks}, fields: flags.keys, limit: limit}
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return runReadMany(ctx, client, options)
			})
		},
	}
	flags.attach(cmd, true)
	countLimitFlag(cmd, &limit, "Maximum records to read from several references; 0 reads all, bounded output reports completeness")
	if !t.HasIDs() {
		cmd.Use, cmd.Short = "get HANDLE|@FILE...", "Fetch "+t.Singular+" records by handle"
	}
	attachReadEnumCompletion(cmd, "/api/"+t.Name+"/{handle}")
	return cmd
}

// getOne reads one stored record, honoring the native read parameters.
func (a *app) getOne(cmd *cobra.Command, t resource.Type, ref string, flags *readFlags) error {
	values, err := flags.values(cmd)
	if err != nil {
		return err
	}
	client, err := a.client(cmd.Context(), true)
	if err != nil {
		return err
	}
	record, err := resource.Get(cmd.Context(), client, t, ref, values)
	if err != nil {
		return err
	}
	if len(flags.keys) == 0 {
		return a.output(cmd, record)
	}
	var object resource.Object
	if err := jsoninput.Decode(record, &object); err != nil {
		return err
	}
	projected, err := resource.Project(object, flags.keys)
	if err != nil {
		return err
	}
	return a.outputValue(cmd, projected)
}

func runReadMany(ctx context.Context, client *gramps.Client, options readManyOptions) (resource.Documents[output.Text], error) {
	total := len(options.Refs)
	if options.limit > 0 && total > options.limit {
		options.Refs = options.Refs[:options.limit]
	}
	records := make([]output.Text, 0, len(options.Refs))
	err := options.Read(ctx, resource.NewLookup(client), func(record output.Text) error {
		// Only get selects fields, and it reads stored records.
		if len(options.fields) > 0 {
			object := record.(resource.Object)
			projected, err := resource.Project(object, options.fields)
			if err != nil {
				return err
			}
			if options.Backlinks {
				projected["backlinks"] = object["backlinks"]
			}
			record = projected
		}
		records = append(records, record)
		return nil
	})
	if err != nil {
		return resource.Documents[output.Text]{}, err
	}
	return resource.Documents[output.Text]{Listing: resource.ListingOf(records, &total, len(records) == total)}, nil
}

// researchViewHelp describes the shared show-view options.
const researchViewHelp = "--sections chooses which linked records to read and --evidence how far to follow citations."

func attachViewFlags(cmd *cobra.Command, options *readManyOptions) {
	if sections := research.Sections(options.Kind); options.Expand && len(sections) > 0 {
		enumListFlag(cmd, &options.View.Sections, "sections", nil, "Research sections (default all)", sections)
	}
	if options.Expand && research.HasView(options.Kind) {
		intRangeFlag(cmd.Flags(), &options.View.LinkedLimit, "linked-limit", 100, 0, math.MaxInt, "must be nonnegative (0 means unbounded)", "Maximum incoming owners, media references or places per section; 0 is unbounded")
		if options.Kind == resource.Families {
			cmd.Flags().Lookup("linked-limit").Usage = "Maximum entries per selected primary family section; 0 is unbounded"
		} else {
			intRangeFlag(cmd.Flags(), &options.View.HierarchyDepth, "hierarchy-depth", 3, 0, 10, "must be 0–10", "Levels of enclosing places above and enclosed places below to read (0–10); boundary handles remain visible")
		}
	}
	if options.Expand && (options.Kind == resource.People || research.HasView(options.Kind)) {
		cmd.Flags().BoolVar(&options.View.NativeDates, "native-dates", false, nativeDatesHelp)
	}
	if options.Expand && (options.Kind == resource.People || options.Kind == resource.Sources || research.HasView(options.Kind)) {
		enumFlag(cmd, &options.View.Evidence, "evidence", "repositories", "Evidence expansion", research.EvidenceLevels())
	}
	countLimitFlag(cmd, &options.limit, "Maximum requested records to read; 0 reads all, bounded output reports completeness")
}

const nativeDatesHelp = "Add each date's stored Gramps date object as date_native"
