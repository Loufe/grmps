package cli

import (
	"context"
	"io"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/research"
	"github.com/spf13/cobra"
)

// showShort describes each record type's readable view.
var showShort = map[resource.Type]string{
	resource.People:       "Show people with their names, external IDs, families, events and evidence",
	resource.Families:     "Show families with their parents, children, events and relationship evidence",
	resource.Events:       "Show events with their participants, place and evidence",
	resource.Places:       "Show places with their enclosing places, events and evidence",
	resource.Citations:    "Show citations with their source, media and the records they support",
	resource.Media:        "Show media records with the records they are attached to and their evidence",
	resource.Sources:      "Show sources with their publication details, repositories and call numbers",
	resource.Repositories: "Show repositories with their type, addresses and URLs",
	resource.Notes:        "Show notes with their type and complete text",
	resource.Tags:         "Show tags with their name, color and priority",
}

func showHelp(kind resource.Type) string {
	long := "Show readable views; one reference returns the view itself and --result record returns the stored records instead. "
	if len(research.Sections(kind)) > 0 {
		long += researchViewHelp + " "
	}
	return long + readManyHelp
}

func showExample(kind resource.Type) string {
	first := "  grmps " + kind.Name + " show " + exampleID(kind)
	if sections := research.Sections(kind); len(sections) > 1 {
		first += " --sections " + sections[0] + "," + sections[1]
	}
	return first + "\n  grmps " + kind.Name + " show @ids.txt"
}

// showCommand reads research views, or the native records with --result record.
func (a *app) showCommand(kind resource.Type) *cobra.Command {
	options := readManyOptions{Selection: research.Selection{Kind: kind, Expand: true}}
	cmd := &cobra.Command{
		Use:     "show ID|HANDLE|@FILE...",
		Short:   showShort[kind],
		Long:    showHelp(kind),
		Example: showExample(kind),
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			refs, err := expandReferences(cmd, args)
			if err != nil {
				return err
			}
			options.Refs = refs
			options.Expand = true
			// Research flags are validated as supplied, even for --result record.
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (any, error) {
				options.Expand = !a.raw
				value, err := runReadMany(ctx, client, options)
				if err != nil {
					return nil, err
				}
				if singleRead(args) && len(value.Records) == 1 {
					return value.Records[0], nil
				}
				if kind == resource.Notes && !a.raw {
					return noteSelection{Listing: value}, nil
				}
				return value, nil
			})
		},
	}
	if !kind.HasIDs() {
		cmd.Use = "show HANDLE|@FILE..."
	}
	attachViewFlags(cmd, &options)
	return cmd
}

// noteSelection preserves each note's full text and paragraph structure in a batch.
type noteSelection struct{ resource.Listing[output.Text] }

func (v noteSelection) WriteText(w io.Writer) error {
	p := output.NewText(w)
	for i, record := range v.Records {
		if i > 0 {
			p.Line()
		}
		p.Document(record)
	}
	v.Completeness(p, "increase or remove --limit")
	return p.Err()
}
