package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/output"
	"github.com/spf13/cobra"
)

const importEvidenceHelp = "Lists bundle images, citations and owners offline. Use --compare-live to review existing originals and evidence before editing import choices. Captures supply image_id or sha256 plus locator, title, date, provenance, original_url and transcript. Use --capture-dir for one JSON object per file. Captures outside the selection appear as unmatched. Exact matches populate the draft. Verify the reading against the original and review the citation groups before preparing the import."

const importEvidenceExample = "  grmps import evidence branch.json --capture-dir captures --save review.json\n  grmps import evidence branch.json --capture @captures.json --jq .draft --save evidence-draft.json"

func (a *app) collectionEvidenceCommand() *cobra.Command {
	var capture, directory string
	var compareLive bool
	cmd := pathArgument(&cobra.Command{
		Use:     "evidence BUNDLE",
		Short:   "List bundle evidence and bind captured readings to the exact originals",
		Long:    importEvidenceHelp,
		Example: importEvidenceExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			bundle, err := collection.LoadBundle(cmd.Context(), args[0])
			if err != nil {
				return fault.InvalidInput(err)
			}
			var mediaRoot string
			if err := a.scopeImportMedia(bundle, &mediaRoot); err != nil {
				return err
			}
			var entries []importplan.CapturedImage
			if capture != "" {
				entries, err = decodeFlag[[]importplan.CapturedImage](cmd, "capture", capture)
				if err != nil {
					return err
				}
			}
			if directory != "" {
				documents, err := readEvidenceCaptureDir(cmd, directory)
				if err != nil {
					return err
				}
				entries = append(entries, documents...)
			}
			report, err := importplan.BindEvidenceCapture(bundle, entries)
			if err != nil {
				return fault.InvalidInput(err)
			}
			if compareLive {
				return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
					return importplan.CompareLiveEvidence(ctx, client, bundle, report)
				})
			}
			return a.outputValue(cmd, report)
		},
	}, 0, completeFile)
	inputFlag(cmd, &capture, "capture", "Captured image details as a JSON array, @FILE or @-")
	cmd.Flags().BoolVar(&compareLive, "compare-live", false, "Compare originals and evidence with the live tree")
	directoryFlag(cmd, &directory, "capture-dir", "Directory of JSON files, one captured image object per file")
	return cmd
}

func readEvidenceCaptureDir(cmd *cobra.Command, directory string) ([]importplan.CapturedImage, error) {
	files, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	entries := []importplan.CapturedImage{}
	for _, file := range files {
		if file.IsDir() || filepath.Ext(file.Name()) != ".json" {
			continue
		}
		entry, err := decodeFlag[importplan.CapturedImage](cmd, "capture-dir", "@"+filepath.Join(directory, file.Name()))
		if err != nil {
			return nil, fmt.Errorf("capture %q: %w", file.Name(), err)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

const importCaptureHelp = "Validates one captured image before a bundle is available. Pass an original image_id or SHA-256 and the locator, title, date, provenance, original_url and transcript you captured. The date and URL are checked when provided. Save each capture as its own JSON file for the later evidence inventory."

func (a *app) collectionCaptureCommand() *cobra.Command {
	var input string
	cmd := &cobra.Command{
		Use:     "capture-evidence",
		Short:   "Validate and save evidence captured while viewing an original",
		Long:    importCaptureHelp,
		Example: "  grmps import capture-evidence --input @- --save captures/example.json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			capture, err := decodeFlag[importplan.CapturedImage](cmd, "input", input)
			if err != nil {
				return err
			}
			if err := capture.Validate(); err != nil {
				return fault.InvalidInput(err)
			}
			return a.outputValue(cmd, capture)
		},
	}
	inputFlag(cmd, &input, "input", "One captured image as JSON, @FILE or @-")
	requireFlags(cmd, "input")
	return cmd
}
