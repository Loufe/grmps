package cli

import "github.com/spf13/cobra"

const importFormatsExample = "  grmps import formats"

func (a *app) importCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "import",
		Short: "Import selected people from a collection, or a whole file through a Gramps importer",
	}
	root.AddCommand(&cobra.Command{
		Use:     "formats",
		Short:   "List the file formats the server can import",
		Example: importFormatsExample,
		Args:    cobra.NoArgs,
		RunE:    func(cmd *cobra.Command, _ []string) error { return a.get(cmd, "importers/", nil) },
	})
	root.AddCommand(a.nativeImportCommand("import"))
	root.AddCommand(a.collectionImportCommands()...)
	return root
}
