package cli

import (
	"context"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/media"
	"github.com/spf13/cobra"
)

const mediaUploadExample = "  grmps media upload scan-0042.jpg --title 'Baptism register, Example Parish, 1880, p. 12' --citation C0001 --to event:E0001 --dry-run"

const mediaUploadHelp = "The file is uploaded unchanged and checked by downloading it again; then the title, --citation evidence and --to links are added, and the original filename is kept as an attribute. If a later step fails, --resume ID finishes without uploading again."

func (a *app) mediaUploadCommand() *cobra.Command {
	var o media.UploadOptions
	cmd := pathArgument(&cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "upload FILE",
		Short:       "Upload a file as a new media record with its title, evidence and links",
		Example:     mediaUploadExample,
		Long:        mediaUploadHelp,
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.File = args[0]
			if err := o.Validate(); err != nil {
				return fault.InvalidInput(err)
			}
			if err := validateRegularInput(cmd, o.File); err != nil {
				return err
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return media.Upload(ctx, runtime, o)
			})
		},
	}, 0, completeFile)
	cmd.Flags().StringVar(&o.MIME, "mime", "", "MIME type (default extension or detected content)")
	cmd.Flags().StringVar(&o.Filename, "filename", "", "Original filename (default local basename)")
	cmd.Flags().StringVar(&o.Title, "title", "", "Description (default original filename)")
	cmd.Flags().StringVar(&o.OriginalURL, "original-url", "", "Original document's http(s) URL")
	cmd.Flags().StringVar(&o.Resume, "resume", "", "Existing media ID or handle; verify file and resume metadata/links")
	cmd.Flags().StringArrayVar(&o.Citations, "citation", nil, "Evidence citation ID or handle (repeatable)")
	cmd.Flags().StringArrayVar(&o.To, "to", nil, "Attach media at TYPE:ID[/PATH] (default media_list; repeatable)")
	attachReviewFlags(cmd, previewOnly, &o.DryRun, nil, "Resolve evidence and preview upload, metadata and attachments without writing")
	return cmd
}

const mediaVerifyExample = "  grmps media verify O0001 scan-0042.jpg"

func (a *app) mediaVerifyCommand() *cobra.Command {
	cmd := pathArgument(&cobra.Command{
		Use:     "verify GRAMPS_ID|HANDLE FILE",
		Short:   "Check that the server's file matches a local file",
		Example: mediaVerifyExample,
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			file, err := fileinput.Open(cmd.Context(), args[1])
			if err != nil {
				return err
			}
			defer func() { _ = file.Close() }()
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return resource.VerifyMedia(ctx, client, args[0], file)
			})
		},
	}, 1, completeFile)
	return cmd
}
