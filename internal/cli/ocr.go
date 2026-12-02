package cli

import (
	"context"
	"io"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/spf13/cobra"
)

type ocrOptions struct {
	endpoint.OCROptions
	output string
}

const ocrLanguagesExample = "  grmps media ocr languages"

const ocrRunHelp = "--lang chooses installed languages; combine them with +. Without --wait or --output the job ID is returned; --output waits and saves the text. The result is not attached to anything: check it, then save it with notes create."

const ocrRunExample = "  grmps media ocr run O0001 --lang eng --output transcript.txt\n  grmps notes create --type Transcript --text @transcript.txt --to media:O0001 --preformatted"

func (a *app) ocrCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ocr",
		Short: "Recognize text in images without changing records",
	}
	cmd.AddCommand(&cobra.Command{
		Use:     "languages",
		Short:   "List the text recognition languages the server has",
		Example: ocrLanguagesExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return endpoint.DiscoverOCR(ctx, client)
			})
		},
	})
	var options ocrOptions
	run := &cobra.Command{
		Use:     "run GRAMPS_ID|HANDLE",
		Short:   "Recognize the text in an image",
		Long:    ocrRunHelp,
		Example: ocrRunExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Ref = args[0]
			if err := options.Validate(); err != nil {
				return fault.InvalidInput(err)
			}
			return runDelivery(a, cmd, options.output, a.timeout, func(ctx context.Context, client *gramps.Client, claim deliverFunc) (*endpoint.OCRResult, error) {
				var result *endpoint.OCRResult
				err := claim(func(writer io.Writer) error {
					var err error
					result, err = endpoint.OCR(ctx, client, options.OCROptions, writer)
					return err
				})
				return result, err
			})
		},
	}
	run.Flags().StringVar(&options.Language, "lang", "", "Installed Tesseract language code(s), e.g. eng or eng+deu")
	requireFlags(run, "lang")
	enumFlag(run, &options.Format, "ocr-format", "string", "OCR result format", endpoint.OCRFormats())
	outputFlag(run, &options.output, "Save unchanged OCR text/data to a new file, or - for stdout; implies waiting")
	jobFlags(run, &options.NativeOptions, jobFlagHelp{wait: "Wait for the dispatched OCR job without restarting it", maxWait: "Maximum time for discovery, dispatch, waiting and original verification", pollInterval: jobPollHelp})
	cmd.AddCommand(run)
	return cmd
}
