package cli

import (
	"context"
	"fmt"
	"math"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/spf13/cobra"
)

const mediaDownloadHelp = "--output saves to a new file, or - writes the bytes to standard output. The media record is not changed."

const mediaDownloadExample = "  grmps media download O0001 --output scan.jpg"

const mediaPreviewExample = "  grmps media preview O0001 --image-format png --output preview.png"

const mediaThumbnailExample = "  grmps media thumbnail O0001 --size 300 --image-format png --output thumb.png"

const mediaCropExample = "  grmps media crop O0001 --region 10,20,40,60 --image-format png --output face.png"

const mediaTileExample = "  grmps media tile O0001 --z 12 --x 1144 --y 1493 --output tile.png"

const mediaTileHelp = "Returns one Web Mercator PNG tile, chosen with --z, --x and --y, from an image that has a map position (see maps media edit). Above --max-zoom the tile is transparent. " + mediaDownloadHelp

const mediaRenditionHelp = " The server sends AVIF images; --image-format png or jpeg converts them locally for viewers that cannot show AVIF. Images come from the server's conversion, which can use the first page of a PDF or video."

func (a *app) mediaDownloadCommand(variant string) *cobra.Command {
	view := resource.MediaFileView{Variant: variant}
	name, short, example := "download", "Download the original file unchanged", mediaDownloadExample
	size := 0
	var maxZoom int
	switch variant {
	case "preview":
		name, short, size, example = "preview", "Download a large preview image", 1600, mediaPreviewExample
	case "thumbnail":
		name, short, size, example = "thumbnail", "Download a thumbnail image", 200, mediaThumbnailExample
	case "crop":
		name, short, example = "crop", "Download part of an image, given in percentages", mediaCropExample
	case "tile":
		name, short, example = "tile", "Download a map tile from an image placed on the map", mediaTileExample
	}
	var region, output, imageFormat string
	cmd := &cobra.Command{
		Use:     name + " GRAMPS_ID|HANDLE",
		Short:   short,
		Long:    mediaDownloadHelp,
		Example: example,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if variant == "tile" && cmd.Flags().Changed("max-zoom") {
				view.MaxZoom = &maxZoom
			}
			if cmd.Flags().Changed("region") {
				var err error
				view.Region, err = resource.ParseMediaRegion(region)
				if err != nil {
					return err
				}
			}
			if _, _, err := view.Path("preview"); err != nil {
				return fault.InvalidInput(err)
			}
			if err := resource.ValidateMediaImageFormat(view, imageFormat); err != nil {
				return fault.InvalidInput(err)
			}
			return runDelivery(a, cmd, output, a.timeout, func(ctx context.Context, client *gramps.Client, claim deliverFunc) (*resource.MediaDownload, error) {
				return view.Download(ctx, client, args[0], imageFormat, claim)
			})
		},
	}
	outputFlag(cmd, &output, "Destination file, or - for unchanged raw stdout")
	requireFlags(cmd, "output")
	if variant == "tile" {
		cmd.Long = mediaTileHelp
		// The native tile route matches no negative coordinate and answers it
		// with a 404 that reads as a missing media record (api/__init__.py:1015;
		// see the misleading-refusals server gap).
		for _, flag := range []struct {
			p           *int
			name, usage string
		}{{&view.Z, "z", "XYZ zoom (0–28)"}, {&view.X, "x", "XYZ tile column"}, {&view.Y, "y", "XYZ tile row"}} {
			intRangeFlag(cmd.Flags(), flag.p, flag.name, 0, 0, math.MaxInt, "must be nonnegative", flag.usage)
		}
		cmd.Flags().IntVar(&maxZoom, "max-zoom", 0, "Highest zoom to render; higher requests return a transparent tile")
		for _, name := range []string{"z", "x", "y"} {
			requireFlags(cmd, name)
		}
	} else if variant != "original" {
		cmd.Long += mediaRenditionHelp
		enumFlag(cmd, &imageFormat, "image-format", "native", fmt.Sprintf("Image encoding; png and jpeg (quality %d) convert locally, up to %d MiB and %d million pixels", resource.JPEGQuality, resource.MaxRenditionBytes>>20, resource.MaxRenditionPixels/1_000_000), []string{"native", "png", "jpeg"})
		cmd.Flags().IntVar(&view.Size, "size", size, "Longest side in pixels; crop accepts 0 for original cropped dimensions")
		cmd.Flags().StringVar(&region, "region", "", "Crop X1,Y1,X2,Y2 in integer percentages before resizing")
		cmd.Flags().BoolVar(&view.Square, "square", false, "Return a centered square image")
		if variant == "crop" {
			requireFlags(cmd, "region")
		}
	}
	return cmd
}
