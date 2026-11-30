package media

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
)

// FaceTagOptions select a reviewed crop: Region, or Face in a saved Detection.
type FaceTagOptions struct {
	Ref, Person, Region, Replace string
	Detection                    *endpoint.FaceDetection
	Face                         int
	DryRun                       bool
}

func (options FaceTagOptions) Validate() error {
	if options.Person == "" || (options.Region == "") == (options.Detection == nil) {
		return errors.New("person and exactly one reviewed region or saved detection are required")
	}
	for _, text := range []string{options.Region, options.Replace} {
		if text != "" {
			if _, err := resource.ParseMediaRegion(text); err != nil {
				return err
			}
		}
	}
	if options.Detection != nil {
		_, err := options.Detection.SelectedRegion(options.Face)
		return err
	}
	return nil
}

// FaceTag attaches a reviewed crop to a person. The image original is
// rechecked under the write lock before the person update.
func FaceTag(ctx context.Context, runtime write.Runtime, options FaceTagOptions) (write.MutationResult, error) {
	if err := options.Validate(); err != nil {
		return write.MutationResult{}, fault.InvalidInput(err)
	}
	var region, old []int
	var err error
	if options.Region != "" {
		region, err = resource.ParseMediaRegion(options.Region)
		if err != nil {
			return write.MutationResult{}, err
		}
	}
	if options.Replace != "" {
		old, err = resource.ParseMediaRegion(options.Replace)
		if err != nil {
			return write.MutationResult{}, err
		}
	}
	lookup := resource.NewLookup(runtime.Client())
	media, err := lookup.Find(ctx, resource.Media, options.Ref)
	if err != nil {
		return write.MutationResult{}, err
	}
	if !strings.HasPrefix(media.Str("mime"), "image/") {
		return write.MutationResult{}, errors.New("face tagging requires an image original")
	}
	if options.Detection != nil {
		region, err = options.Detection.ReviewedRegion(media, options.Face)
		if err != nil {
			return write.MutationResult{}, err
		}
	}
	plan, err := planFaceTag(ctx, lookup, options.Person, media, region, old)
	if err != nil {
		return write.MutationResult{}, err
	}
	if options.DryRun {
		return runtime.ApplyMutationPlan(ctx, plan, true)
	}
	session, err := runtime.Acquire(ctx)
	if err != nil {
		return write.MutationResult{}, err
	}
	defer session.Close()
	if err := write.CheckOriginal(ctx, runtime.Client(), resource.Media, media); err != nil {
		return write.MutationResult{}, fmt.Errorf("%w; no write sent", err)
	}
	execution, err := session.Execute(ctx, plan.Steps)
	if err != nil {
		return write.MutationResult{}, err
	}
	return plan.Complete(execution), nil
}

// planFaceTag adds a distinct crop or edits one explicitly selected crop. Link
// identity includes the rectangle; all retained reference metadata is merged.
func planFaceTag(ctx context.Context, lookup *resource.Lookup, person string, media resource.Object, region, oldRegion []int) (write.MutationPlan, error) {
	kind := resource.People
	value := resource.Object{"ref": media.Str("handle"), "rect": region}
	action := "add"
	if oldRegion != nil {
		action = "replace"
		value = resource.Object{"match": map[string]any{"ref": media.Str("handle"), "rect": oldRegion}, "value": map[string]any{"rect": region}}
	}
	operation, err := resource.NewLinkOperation(kind, action, "media_list", value)
	if err != nil {
		return write.MutationPlan{}, err
	}
	return write.PlanPrepared(ctx, lookup, write.MutationInput{Kind: kind, Ref: person}, func(_ context.Context, _ *resource.Lookup, record resource.Object) (resource.Object, error) {
		err := resource.EditLink(record, operation)
		return record, err
	})
}
