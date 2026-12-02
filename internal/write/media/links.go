package media

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"mime"
	"path/filepath"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func mediaAttachment(subject string) (resource.Type, string, string, error) {
	kind, ref, path, err := resource.ParseSubject(subject)
	if err != nil {
		return kind, ref, path, err
	}
	if path == "" {
		path = "media_list"
	}
	parts := strings.Split(path, ".")
	if target, ok := resource.LinkListTarget(parts[len(parts)-1]); !ok || target != resource.Media {
		return kind, ref, path, fault.InvalidInput(errors.New("media attachment path must end in media_list"))
	}
	_, err = resource.WritablePath(kind, path)
	return kind, ref, path, err
}

// mediaLink retains a resolved attachment intent and its pre-upload snapshot.
// Rendering with the assigned handle cannot mistake an existing reference for
// an attachment to the new upload.
type mediaLink struct {
	kind   resource.Type
	ref    string
	before resource.Object
	edit   resource.LinkOperation
}

type mediaLinks []mediaLink

func (links mediaLinks) subjects() []write.Subject {
	subjects := make([]write.Subject, len(links))
	for i, link := range links {
		subjects[i] = write.Subject{Ref: link.ref, Kind: link.kind, Record: link.before}
	}
	return subjects
}

func prepareMediaLinks(ctx context.Context, lookup *resource.Lookup, refs []string, native []planmodel.MediaLinkInput) (mediaLinks, error) {
	links := make([]planmodel.MediaLinkInput, 0, len(refs)+len(native))
	for _, ref := range refs {
		links = append(links, planmodel.MediaLinkInput{To: ref})
	}
	links = append(links, native...)
	prepared := make(mediaLinks, 0, len(links))
	for _, link := range links {
		kind, ref, path, err := mediaAttachment(link.To)
		if err != nil {
			return nil, err
		}
		identity, _, _ := strings.Cut(link.To, "/")
		before, err := lookup.Find(ctx, kind, ref)
		if err != nil {
			return nil, err
		}
		input, err := resource.Clone(link.Input)
		if err != nil {
			return nil, err
		}
		if input == nil {
			input = resource.Object{}
		}
		if err := resource.ResolveReferences(ctx, lookup, input, resource.Type{}); err != nil {
			return nil, err
		}
		input["ref"] = "preview"
		edit, err := resource.NewLinkOperation(kind, "add", path, input)
		if err != nil {
			return nil, err
		}
		prepared = append(prepared, mediaLink{kind: kind, ref: identity, before: before, edit: edit})
	}
	return prepared, nil
}

// steps combines attachments to the same owner without changing the intents or
// their original snapshots, so it also supports previews and explicit resumes.
func (links mediaLinks) steps(handle string) ([]write.Step, error) {
	edits := write.StepEdits{}
	for _, link := range links {
		edit := link.edit
		edit.Match, edit.Value = maps.Clone(edit.Match), maps.Clone(edit.Value)
		edit.Match["ref"], edit.Value["ref"] = handle, handle
		if err := edits.Apply(link.kind, link.ref, link.before, func(after resource.Object) error {
			return resource.EditLink(after, edit)
		}); err != nil {
			return nil, err
		}
	}
	return edits.Steps(), nil
}

// PlanSaved prepares media metadata, attachments and any saved upload without writing.
func PlanSaved(ctx context.Context, lookup *resource.Lookup, op planmodel.Operation) (write.MutationPlan, *planmodel.SavedUpload, error) {
	var mutation write.MutationPlan
	var upload *planmodel.SavedUpload
	var err error
	if op.Upload != nil {
		mutation, upload, err = planSavedUpload(ctx, lookup, op)
	} else {
		mutation, err = write.PlanRecord(ctx, lookup, write.MutationInput{Kind: resource.Media, Ref: op.Ref, Input: op.Input})
	}
	if err != nil {
		return mutation, nil, err
	}
	record := mutation.Result.Record
	if len(mutation.Steps) > 0 {
		record = mutation.Steps[mutation.RecordStep].After
	}
	links, err := prepareMediaLinks(ctx, lookup, op.To, op.MediaLinks)
	if err != nil {
		return mutation, nil, err
	}
	steps, err := links.steps(record.Str("handle"))
	if err != nil {
		return mutation, nil, err
	}
	mutation.Steps = append(mutation.Steps, steps...)
	return mutation, upload, nil
}

func planSavedUpload(ctx context.Context, lookup *resource.Lookup, op planmodel.Operation) (write.MutationPlan, *planmodel.SavedUpload, error) {
	kind := resource.Media
	var mutation write.MutationPlan
	original, err := resource.InspectMedia(ctx, op.Upload.File, nil)
	if err != nil {
		return mutation, nil, err
	}
	digest := original.SHA256
	if op.Upload.SHA256 != "" && (op.Upload.SHA256 != digest || op.Upload.Bytes != original.Bytes) {
		return mutation, nil, fmt.Errorf("upload original differs from its manifest")
	}
	contentType := op.Upload.MIME
	if contentType == "" {
		contentType = original.MIME
	}
	contentType, _, err = mime.ParseMediaType(contentType)
	if err != nil {
		return mutation, nil, err
	}
	input, err := resource.MutationPatch(kind, op.Input, nil, nil)
	if err != nil {
		return mutation, nil, err
	}
	if err := resource.ResolveReferences(ctx, lookup, input, resource.Type{}); err != nil {
		return mutation, nil, err
	}
	step, err := write.Create(kind, input)
	if err != nil {
		return mutation, nil, err
	}
	mutation = write.MutationPlan{Steps: []write.Step{step}, RecordStep: 0, Result: write.MutationResult{Kind: step.Type, Record: step.After}}
	file, err := filepath.Abs(op.Upload.File)
	if err != nil {
		return mutation, nil, err
	}
	return mutation, &planmodel.SavedUpload{Placeholder: step.After.Str("handle"), File: file, SHA256: digest, Bytes: original.Bytes, MIME: contentType}, nil
}
