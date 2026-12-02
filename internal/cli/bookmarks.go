package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/settings"
	"github.com/spf13/cobra"
)

const bookmarksHelp = "Tree bookmarks are stored in the Gramps tree and shared with Gramps desktop. The web interface keeps its own bookmarks in each browser; export and import exchange them through a file, and nothing is synchronized automatically."

const bookmarksListExample = "  grmps bookmarks list people"

const bookmarksListHelp = "A bookmark whose record no longer exists is marked dangling. Without TYPE every bookmark list is shown."

const bookmarksGetExample = "  grmps bookmarks get people I0001"

const bookmarkMutationHelp = "Preview with --dry-run, then optionally confirm with --expect REVIEW_HASH. The result reports the list before the change as before. The web interface shows its own browser bookmarks, not these."

func bookmarkMutationExample(action string) string {
	return "  grmps bookmarks " + action + " people I0001 --dry-run"
}

func (a *app) bookmarksCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "bookmarks",
		Short: "Manage the bookmarks stored in the tree",
		Long:  bookmarksHelp,
	}
	group.AddCommand(&cobra.Command{
		ValidArgsFunction: completeArg(0, completeTypes(false)),
		Use:               "list [TYPE]",
		Short:             "List tree bookmarks in order with record IDs and summaries",
		Example:           bookmarksListExample,
		Long:              bookmarksListHelp,
		Args:              cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var kind resource.Type
			if len(args) > 0 {
				var err error
				if kind, err = endpoint.BookmarkKind(args[0]); err != nil {
					return fault.InvalidInput(err)
				}
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return endpoint.ListBookmarks(ctx, client, kind)
			})
		},
	})
	group.AddCommand(&cobra.Command{
		ValidArgsFunction: completeArg(0, completeTypes(false)),
		Use:               "get TYPE ID|HANDLE",
		Short:             "Show whether a record is bookmarked",
		Example:           bookmarksGetExample,
		Args:              cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			kind, err := endpoint.BookmarkKind(args[0])
			if err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return endpoint.GetBookmark(ctx, client, kind, args[1])
			})
		},
	})
	for _, action := range []string{"add", "delete"} {
		var dryRun bool
		var expect string
		cmd := &cobra.Command{
			ValidArgsFunction: completeArg(0, completeTypes(false)),
			Use:               action + " TYPE ID|HANDLE",
			Annotations:       map[string]string{"write": "true"},
			Short:             map[string]string{"add": "Add a record to the tree bookmarks", "delete": "Remove a record from the tree bookmarks"}[action],
			Example:           bookmarkMutationExample(action),
			Args:              cobra.ExactArgs(2),
			Long:              bookmarkMutationHelp,
			RunE: func(cmd *cobra.Command, args []string) error {
				kind, err := endpoint.BookmarkKind(args[0])
				if err != nil {
					return err
				}
				return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
					return settings.Bookmark(ctx, runtime, settings.BookmarkOptions{Input: settings.BookmarkInput{Kind: kind, Ref: args[1], Action: action}, DryRun: dryRun, Expect: expect})
				})
			},
		}
		attachReviewFlags(cmd, expectOptional, &dryRun, &expect, "Preview the bookmark change without writing")
		group.AddCommand(cmd)
	}
	group.AddCommand(a.bookmarksExportCommand(), a.bookmarksImportCommand())
	return group
}

const bookmarksExportExample = "  grmps bookmarks export --tree TREE_ID --output bookmarks.json"

const bookmarksExportHelp = "The file uses the web interface's bookmark format for --tree. When pasting it into a browser's storage, keep the entries that browser holds for other trees. Bookmarks pointing to missing records are kept and reported."

func (a *app) bookmarksExportCommand() *cobra.Command {
	var tree, path string
	cmd := &cobra.Command{
		Use:     "export",
		Short:   "Save the tree bookmarks as a browser bookmark file",
		Example: bookmarksExportExample,
		Long:    bookmarksExportHelp,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				file, report, err := endpoint.BrowserBookmarkExport(ctx, client, tree)
				if err != nil {
					return nil, err
				}
				if err := writeNewJSON(path, file); err != nil {
					return nil, err
				}
				report.File = path
				return report, nil
			})
		},
	}
	cmd.Flags().StringVar(&tree, "tree", "", "Require this tree ID and key the file by it")
	savedFileFlag(cmd, &path, "output", "New browser bookmark JSON file; refuse overwrites")
	requireFlags(cmd, "tree")
	requireFlags(cmd, "output")
	return cmd
}

const bookmarksImportExample = "  grmps bookmarks import bookmarks.json --tree TREE_ID --dry-run"

const bookmarksImportHelp = "Reads the entry for --tree and appends the bookmarks the tree lacks, in file order. Tree bookmarks are never removed or reordered; differences are reported. Preview with --dry-run, then confirm with --expect REVIEW_HASH."

func (a *app) bookmarksImportCommand() *cobra.Command {
	options := settings.BookmarkImportOptions{}
	cmd := pathArgument(&cobra.Command{
		Use:         "import FILE",
		Annotations: map[string]string{"write": "true"},
		Short:       "Add bookmarks from a browser bookmark file to the tree bookmarks",
		Example:     bookmarksImportExample,
		Long:        bookmarksImportHelp,
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := fileinput.Read(cmd.Context(), args[0], fileinput.MaxBufferedInputBytes)
			if err != nil {
				return err
			}
			options.Input.Lists, err = endpoint.BrowserBookmarks(data, options.Input.Tree)
			if err != nil {
				return err
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return settings.BookmarkImport(ctx, runtime, options)
			})
		},
	}, 0, completeFile)
	cmd.Flags().StringVar(&options.Input.Tree, "tree", "", "Tree ID to read from FILE; must be the session's tree")
	attachReviewFlags(cmd, expectRequired, &options.DryRun, &options.Expect, "Preview the bookmark change without writing")
	requireFlags(cmd, "tree")
	return cmd
}
