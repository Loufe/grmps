package cli

import (
	"context"
	"io"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/collection/readers"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/spf13/cobra"
)

const collectionHelp = "Reads RootsMagic (.rmtree), Gramps XML (.gramps) and GEDCOM 5.5 to 7 files (UTF-8, or UTF-16, Windows-1252 and ANSEL for older GEDCOM) without changing them. IDs belong to the file, not to your tree. --media-root points at the original media files so they can be found and checked; data that an import cannot convert is reported as unconverted."

const collectionInspectExample = "  grmps collection inspect tree.rmtree --media-root tree_media"

const collectionPeopleHelp = "Matches primary and alternate names and nicknames, ignoring case; --birth-year and --death-year narrow the result. --all returns every match."

const collectionPeopleExample = "  grmps collection people tree.rmtree --search Sample --all\n  grmps collection people family.ged --search Maria --birth-year 1880"

const collectionShowHelp = "PERSON_REF is a person:ID reference from collection people. Evidence stays with the person, name, event or family it supports; --sections chooses the detail sections."

const collectionShowExample = "  grmps collection show tree.rmtree person:123"

const collectionExtractHelp = "Start from --person seeds and add --ancestors and --descendants generations; --siblings adds brothers and sisters and --include-spouses adds partners without their relatives. Relatives outside the selection are kept as boundaries to match or omit during import."

const collectionExtractExample = "  grmps collection extract tree.rmtree --person person:123 --ancestors 2 --media-root tree_media --output branch.json"

func (a *app) collectionCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "collection",
		Short: "Inspect local genealogy files without connecting to Gramps",
		Long:  collectionHelp,
	}
	var read collection.ReadOptions
	pathFlag(root, root.PersistentFlags(), &read.MediaRoot, "media-root", "Root of original media files; resolve stored paths, then unique basenames", completeDirectory, pathRead)
	inspect := pathArgument(&cobra.Command{
		Use:     "inspect FILE",
		Short:   "Summarize a file: checksum, record counts, identities and problems",
		Example: collectionInspectExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			value, err := runCollectionInspect(cmd.Context(), args[0], read, a.raw)
			if err != nil {
				return err
			}
			return a.outputValue(cmd, value)
		},
	}, 0, completeFile)
	var people collection.PeopleOptions
	var paging pageFlags
	list := pathArgument(&cobra.Command{
		Use:     "people FILE",
		Short:   "List or search the people in a file",
		Long:    collectionPeopleHelp,
		Example: collectionPeopleExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			value, err := runCollectionPeople(cmd.Context(), args[0], read, people, paging.Paging, a.raw)
			if err != nil {
				return err
			}
			return a.outputValue(cmd, value)
		},
	}, 0, completeFile)
	list.Flags().StringVar(&people.Search, "search", "", "Filter primary/alternate names and nicknames (case-insensitive substring)")
	list.Flags().IntVar(&people.BirthYear, "birth-year", 0, "Filter by the year of the primary or first dated birth; a dual year such as 1700/01 is 1701 (0 disables)")
	list.Flags().IntVar(&people.DeathYear, "death-year", 0, "Filter by the year of the primary or first dated death; a dual year such as 1700/01 is 1701 (0 disables)")
	paging.attach(list, "people", true)
	var include []string
	show := pathArgument(&cobra.Command{
		Use:     "show FILE PERSON_REF",
		Short:   "Show a person in a file with family, evidence and media",
		Long:    collectionShowHelp,
		Example: collectionShowExample,
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			value, err := runCollectionShow(cmd.Context(), args[0], args[1], read, collection.ShowOptions{Include: include, Raw: a.raw})
			if err != nil {
				return err
			}
			return a.outputValue(cmd, value)
		},
	}, 0, completeFile)
	enumListFlag(show, &include, "sections", collection.ShowSections, "Detail sections, comma-separated", collection.ShowSections)
	var selection collection.Selection
	var outputPath string
	extract := pathArgument(&cobra.Command{
		Use:     "extract FILE",
		Short:   "Save a branch of people, their evidence and media as an import bundle",
		Long:    collectionExtractHelp,
		Example: collectionExtractExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			bundle, err := runCollectionExtract(cmd.Context(), args[0], read, selection)
			if err != nil {
				return err
			}
			if err := atomicfile.Create(outputPath, func(w io.Writer) error { return collection.EncodeBundle(cmd.Context(), w, bundle) }); err != nil {
				return err
			}
			if a.raw {
				return a.outputValue(cmd, bundle)
			}
			return a.outputValue(cmd, extractedBundle{Bundle: outputPath, BundleSummary: bundle.Summary()})
		},
	}, 0, completeFile)
	extract.Flags().StringArrayVar(&selection.People, "person", nil, "Source person:ID seed (repeatable)")
	extract.Flags().StringArrayVar(&selection.Exclude, "exclude", nil, "Source person:ID to exclude from traversal (repeatable)")
	extract.Flags().IntVar(&selection.Ancestors, "ancestors", 0, "Ancestor generations from seeds (0–20)")
	extract.Flags().IntVar(&selection.Descendants, "descendants", 0, "Descendant generations from seeds (0–20)")
	extract.Flags().BoolVar(&selection.Siblings, "siblings", false, "Include full and half siblings of seeds")
	extract.Flags().BoolVar(&selection.Spouses, "include-spouses", false, "Include spouses of selected people without further traversal")
	extract.Flags().IntVar(&selection.MaxPeople, "max-people", 500, "Maximum selected people (1–10000; completeness reports truncation)")
	savedFileFlag(extract, &outputPath, "output", "New private bundle file (refuse overwrites)")
	requireFlags(extract, "person")
	requireFlags(extract, "output")
	root.AddCommand(inspect, list, show, extract)
	return root
}
func runCollectionExtract(ctx context.Context, path string, read collection.ReadOptions, o collection.Selection) (collection.Bundle, error) {
	if err := o.Validate(); err != nil {
		return collection.Bundle{}, err
	}
	s, err := readers.Read(ctx, path, read)
	if err != nil {
		return collection.Bundle{}, err
	}
	return s.Extract(ctx, o)
}
func runCollectionInspect(ctx context.Context, path string, read collection.ReadOptions, raw bool) (output.Text, error) {
	s, err := readers.Read(ctx, path, read)
	if err != nil {
		return nil, err
	}
	if raw {
		return s, nil
	}
	return s.Summary(), nil
}

// runCollectionPeople pages the matching people of a file: their summaries, or
// their records when full.
func runCollectionPeople(ctx context.Context, path string, read collection.ReadOptions, o collection.PeopleOptions, paging resource.Paging, full bool) (output.Text, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	s, err := readers.Read(ctx, path, read)
	if err != nil {
		return nil, err
	}
	people, err := s.People(ctx, o)
	if err != nil {
		return nil, err
	}
	selected, complete, next := resource.PageOf(people, paging)
	total := len(people)
	if full {
		records := make([]collection.Record, len(selected))
		for i, person := range selected {
			records[i] = *person
		}
		return resource.DocumentPage[collection.Record]{Page: pageEnvelope(records, &total, complete, paging, next)}, nil
	}
	summaries := make([]collection.PersonSummary, len(selected))
	for i, person := range selected {
		summaries[i] = s.PersonSummary(person)
	}
	return localPeoplePage{pageEnvelope(summaries, &total, complete, paging, next)}, nil
}
func runCollectionShow(ctx context.Context, path, ref string, read collection.ReadOptions, o collection.ShowOptions) (output.Text, error) {
	s, err := readers.Read(ctx, path, read)
	if err != nil {
		return nil, err
	}
	return s.Show(ctx, ref, o)
}

// extractedBundle is the file an extracted bundle was saved to and the bundle's summary.
type extractedBundle struct {
	Bundle string `json:"bundle"`
	collection.BundleSummary
}
