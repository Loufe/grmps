package cli

import (
	"context"
	"io"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/media"
	"github.com/spf13/cobra"
)

const facesDetectExample = "  grmps media faces detect O0001 --output faces.json"

const facesDetectHelp = "Suggests a crop around each face and shows the people already linked to parts of the image. Save the result with --output, check it, then link a face with media faces tag --input and --face. Nothing is changed."

const facesTagExample = "  grmps media faces tag O0001 --person I0001 --region 10,20,40,60 --dry-run\n  grmps media faces tag O0001 --person I0001 --input @faces.json --face 0"

const facesTagHelp = "Give the --person and either a --region in whole percentages or a saved detection with --input and --face. Other links to the image are kept; --replace-region edits an existing crop and keeps its evidence. Detection is optional."

func (a *app) facesCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "faces",
		Short: "Detect faces in images and link face crops to people",
	}
	var output string
	detect := &cobra.Command{
		Use:     "detect GRAMPS_ID|HANDLE",
		Short:   "Detect faces in an image and suggest crops",
		Example: facesDetectExample,
		Long:    facesDetectHelp,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDelivery(a, cmd, output, a.timeout, func(ctx context.Context, client *gramps.Client, claim deliverFunc) (*endpoint.FaceDetection, error) {
				var result *endpoint.FaceDetection
				err := claim(func(w io.Writer) error {
					detection, err := endpoint.DetectFaces(ctx, client, args[0])
					if err != nil {
						return err
					}
					data, err := resource.Encode(detection)
					if err == nil {
						result = &detection
					}
					if err == nil && w != nil {
						_, err = w.Write(data)
					}
					return err
				})
				return result, err
			})
		},
	}
	outputFlag(detect, &output, "Save complete detection JSON in a new private file, or - for stdout")
	var options media.FaceTagOptions
	var input string
	tag := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "tag GRAMPS_ID|HANDLE",
		Short:       "Link a crop of an image to a person",
		Example:     facesTagExample,
		Long:        facesTagHelp,
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.Ref = args[0]
			if input != "" {
				detection, err := decodeFlag[endpoint.FaceDetection](cmd, "input", input)
				if err != nil {
					return err
				}
				options.Detection = &detection
			}
			if err := options.Validate(); err != nil {
				return fault.InvalidInput(err)
			}
			return a.runMutation(cmd, func(ctx context.Context, runtime write.Runtime) (write.MutationResult, error) {
				return media.FaceTag(ctx, runtime, options)
			})
		},
	}
	tag.Flags().StringVar(&options.Person, "person", "", "Person ID or handle shown in the crop")
	requireFlags(tag, "person")
	tag.Flags().StringVar(&options.Region, "region", "", "Crop X1,Y1,X2,Y2 in whole percentages")
	inputFlag(tag, &input, "input", "Saved detection JSON, @FILE or @-")
	tag.Flags().IntVar(&options.Face, "face", 0, "Zero-based face index from --input")
	tag.MarkFlagsMutuallyExclusive("region", "input")
	tag.MarkFlagsRequiredTogether("input", "face")
	tag.Flags().StringVar(&options.Replace, "replace-region", "", "Existing X1,Y1,X2,Y2 crop to edit; preserve its reference metadata")
	attachReviewFlags(tag, previewOnly, &options.DryRun, nil, "Preview the person and link changes without writing")
	cmd.AddCommand(detect, tag)
	return cmd
}
