package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/native"
	"github.com/spf13/cobra"
)

const nativeImportHelp = "Preview with --dry-run and the tree's --target-tree UUID, then confirm with --expect REVIEW_HASH and a new --receipt file. If the command is interrupted the server may still finish the job; inspect it with receipt show and finish checking it with receipt verify."

const treeRestoreHelp = nativeImportHelp + "\n\nEvery record is reset to the backup, keeping its IDs and handles; tree settings, surname groups and media files are not restored. It needs a fresh login and permission to import and delete records."

const treeRestoreExample = "  grmps tree restore backup.gramps --target-tree TREE_UUID --dry-run\n  grmps tree restore backup.gramps --target-tree TREE_UUID --expect REVIEW_HASH --receipt restore-receipt.json"

const importFileHelp = nativeImportHelp + "\n\n--extension names a format listed by import formats, such as gramps, ged or csv. The importer adds new records with new IDs and never matches existing people; use import match and prepare for that, or tree restore to reset a tree. Media files are not uploaded."

const importFileExample = "  grmps import file family.ged --extension ged --target-tree TREE_UUID --dry-run\n  grmps import file family.ged --extension ged --target-tree TREE_UUID --expect REVIEW_HASH --receipt import-receipt.json"

const syncApplyHelp = "FILE is the transaction list produced by the Gramps desktop sync addon, covering every record type. Get --target-tree and --baseline from sync status or sync changes, preview with --dry-run, then confirm with --expect REVIEW_HASH and a new --receipt file. Changes that conflict with newer edits are refused, and media files are transferred separately."

const syncApplyExample = "  grmps sync apply changes.json --target-tree TREE_UUID --baseline 1234 --dry-run"

const mediaImportArchiveHelp = nativeImportHelp + "\n\nRecords missing their file are filled, matched by MD5 checksum or, without one, by path or else by a file name unique on both sides, which becomes the record's path unless a different file is stored there. The server offers no preview, so --dry-run shows the CLI's plan; restored files are checked by SHA-256 and length."

const mediaImportArchiveExample = "  grmps media import-archive media.zip --target-tree TREE_UUID --dry-run\n  grmps media import-archive media.zip --target-tree TREE_UUID --expect REVIEW_HASH --receipt archive-receipt.json"

func (a *app) nativeImportCommand(operation string) *cobra.Command {
	opts := native.ImportOptions{Input: native.ImportInput{Operation: operation}}
	// A server job over a whole file is finished with its receipt, which an
	// assistant has no commands for.
	cmd := terminalOnly(pathArgument(&cobra.Command{
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{"write": "true"},
		Long:        nativeImportHelp,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Input.File = args[0]
			if err := opts.Validate(); err != nil {
				return fault.InvalidInput(err)
			}
			if err := validateRegularInput(cmd, opts.Input.File); err != nil {
				return err
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return native.Import(ctx, runtime, opts)
			})
		},
	}, 0, completeFile))
	switch operation {
	case "restore":
		cmd.Use, cmd.Short, opts.Input.Extension = "restore FILE", "Replace every record in the tree with a Gramps XML backup", "gramps"
		cmd.Example = treeRestoreExample
		cmd.Long = treeRestoreHelp
	case "import":
		cmd.Use, cmd.Short = "file FILE", "Add every record in a file through a Gramps importer"
		cmd.Example = importFileExample
		cmd.Long = importFileHelp
		cmd.Flags().StringVar(&opts.Input.Extension, "extension", "", "Importer extension, e.g. gramps or ged (see import formats)")
		requireFlags(cmd, "extension")
	case "sync":
		cmd.Use, cmd.Short = "apply FILE", "Replay changes exported by Gramps desktop synchronization"
		cmd.Example = syncApplyExample
		cmd.Long = syncApplyHelp
		cmd.Flags().StringVar(&opts.Input.FromTransaction, "baseline", "", "Current change ID from sync status or sync changes")
		requireFlags(cmd, "baseline")
		cmd.Flags().StringVar(&opts.Input.Message, "message", "Desktop synchronization", "Description recorded in the tree history")
	case "media_archive":
		cmd.Use, cmd.Short = "import-archive ZIP", "Restore missing media files from a media ZIP archive"
		cmd.Example = mediaImportArchiveExample
		cmd.Long = mediaImportArchiveHelp
	}
	cmd.Flags().StringVar(&opts.Input.TargetTree, "target-tree", "", "Active tree UUID, given exactly")
	requireFlags(cmd, "target-tree")
	nativeWriteFlags(cmd, &opts, "Preview the changes without writing")
	pathFlag(cmd, cmd.Flags(), &opts.Staging, "staging-dir", "Volume/directory for immutable upload snapshots (default system temporary directory)", completeDirectory, pathSave)
	return cmd
}

const receiptShowHelp = "Reads the receipt that import file, tree restore, media import-archive and sync apply save: the operation's state, its server job and what was verified. The receipt is kept after verification. --result record shows the complete receipt, including its reviewed plan. The receipt never retries anything; finish an interrupted operation with receipt verify."

const receiptShowExample = "  grmps receipt show import-receipt.json"

func (a *app) receiptCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "receipt",
		Short: "Inspect and finish verifying server-side operations (imports, restores and syncs)",
	}
	show := pathArgument(&cobra.Command{
		Use:     "show FILE",
		Short:   "Show what a server-side operation saved in its receipt, offline",
		Long:    receiptShowHelp,
		Example: receiptShowExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			value, err := inspectReceipt(cmd.Context(), args[0], a.raw)
			if err != nil {
				return err
			}
			return a.outputValue(cmd, value)
		},
	}, 0, completeFile)
	root.AddCommand(show, a.nativeVerifyCommand())
	return root
}

// inspectReceipt reads a native operation receipt offline. raw returns the
// complete receipt, including its reviewed plan.
func inspectReceipt(ctx context.Context, path string, raw bool) (output.Text, error) {
	receipt, err := native.ReadImportReceipt(ctx, path)
	if err != nil || raw {
		return receipt, err
	}
	return receipt.Summary(), nil
}

const nativeVerifyHelp = "Follows the job in the receipt and checks the resulting records; it never sends the change again. Once the checks pass, later writes are unblocked. If the receipt has no job ID, check the server's jobs first and pass --no-active-job."

const nativeVerifyExample = "  grmps receipt verify import-receipt.json"

func (a *app) nativeVerifyCommand() *cobra.Command {
	var opts job.NativeOptions
	var file string
	var noActive bool
	verify := savedArgument(&cobra.Command{
		Use:         "verify FILE",
		Short:       "Check that an interrupted import, restore or sync finished correctly",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{"write": "true"},
		Long:        nativeVerifyHelp,
		Example:     nativeVerifyExample,
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := native.ReadImportReceipt(cmd.Context(), args[0]); err != nil {
				return err
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return native.RecoverImport(ctx, runtime, args[0], file, noActive, opts)
			})
		},
	}, completeFile)
	jobFlags(verify, &opts, phasedJobHelp(true))
	fileFlag(verify, &file, "file", "Unchanged original backup at a moved path (restore verification only)")
	verify.Flags().BoolVar(&noActive, "no-active-job", false, "Confirm you checked the server's jobs and no job without a recorded ID remains")
	return verify
}
