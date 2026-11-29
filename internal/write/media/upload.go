// Package media uploads, replaces and attaches Gramps media through guarded
// write sessions. Originals are staged as private immutable snapshots so the
// bytes sent are the bytes verified; reference links and face tags are planned
// as ordinary write steps.
package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"path/filepath"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/stagedfile"
	"github.com/Loufe/grmps/internal/write"
)

type UploadOptions struct {
	File, MIME, Filename, Title, OriginalURL, Resume string
	Citations, To                                    []string
	DryRun                                           bool
}

func (o UploadOptions) Validate() error {
	if err := resource.ValidateOriginalURL(o.OriginalURL); err != nil {
		return err
	}
	if o.Filename == "" {
		o.Filename = filepath.Base(o.File)
	}
	if o.Filename == "." || o.Filename == ".." || o.Filename == "" || filepath.Base(o.Filename) != o.Filename || strings.ContainsAny(o.Filename, "\\\r\n\x00") {
		return fmt.Errorf("filename must be a basename")
	}
	if o.MIME != "" {
		if _, _, err := mime.ParseMediaType(o.MIME); err != nil {
			return fmt.Errorf("invalid MIME type: %w", err)
		}
	}
	for _, subject := range o.To {
		if _, _, _, err := mediaAttachment(subject); err != nil {
			return err
		}
	}
	return nil
}

func Upload(ctx context.Context, runtime write.Runtime, o UploadOptions) (write.Result, error) {
	if err := o.Validate(); err != nil {
		return write.Result{}, fault.InvalidInput(err)
	}
	if o.Filename == "" {
		o.Filename = filepath.Base(o.File)
	}
	original, snapshot, err := readMediaOriginal(ctx, o.File, o.DryRun)
	if err != nil {
		return write.Result{}, err
	}
	if snapshot != nil {
		defer func() { _ = snapshot.Close() }()
	}
	o, err = uploadOriginalOptions(o, original)
	if err != nil {
		return write.Result{}, err
	}
	if o.DryRun {
		plan, err := prepareMediaUpload(ctx, runtime.Client(), o)
		if err != nil {
			return write.Result{}, err
		}
		return previewMediaUpload(o, original, plan)
	}
	session, err := runtime.Acquire(ctx)
	if err != nil {
		return write.Result{}, err
	}
	defer session.Close()
	plan, err := prepareMediaUpload(ctx, runtime.Client(), o)
	if err != nil {
		return write.Result{}, err
	}
	change, err := checkMediaUploadPlan(ctx, session, o, plan)
	if err != nil {
		return write.Result{}, err
	}
	return uploadMediaPlan(ctx, session, change, snapshot, o, plan)
}

func uploadMediaPlan(ctx context.Context, session *write.Session, change write.Change, snapshot *stagedfile.Snapshot, o UploadOptions, plan mediaUploadPlan) (result write.Result, err error) {
	defer func() {
		if err != nil && result.Outcome.Outcome == "" {
			result.Outcome = write.FailureOutcome(err)
		}
	}()
	client, original := session.Client(), snapshot.Original()
	kind := resource.Media
	citations, before, handle, links := plan.citations, plan.before, plan.handle, plan.links
	outcome := write.Unchanged()
	// creation is the uploaded record's effect; nil when resuming.
	var creation *planmodel.RecordEffect
	var executionEffects []planmodel.RecordEffect
	if before == nil {
		before, outcome, err = uploadOriginal(ctx, session, change, snapshot, o.MIME)
		if err != nil {
			return write.Result{}, err
		}
		handle = before.Str("handle")
		creation = &planmodel.RecordEffect{Type: kind, Handle: handle, After: before}
	}
	observe.Emit(ctx, observe.Event{Kind: "progress", Message: "Media: verify original file"})
	fail := func(stage string, err error) (write.Result, error) {
		return mediaWorkflowFailure(stage, err, outcome, creation, executionEffects, before, o.File)
	}
	verification, err := resource.VerifyMediaDigest(ctx, client, handle, original.FileDigest)
	if err != nil {
		return fail("original file verification", err)
	}
	if before.Str("mime") != o.MIME {
		return fail("MIME verification", fmt.Errorf("stored MIME %q differs from %q", before.Str("mime"), o.MIME))
	}
	if creation != nil {
		outcome.Verified = true
		outcome.Affected[0].Verified = true
		// The metadata update is guarded against the rendered record.
		before, err = write.Rendered(ctx, client, kind, creation.After)
		if err != nil {
			return fail("metadata preparation", err)
		}
	}
	observe.Emit(ctx, observe.Event{Kind: "progress", Message: "Media: original file verified; prepare metadata and attachments"})
	steps, err := mediaWorkflowSteps(before, o, citations, links)
	if err != nil {
		return fail("metadata or attachment preparation", err)
	}
	execution, err := session.ExecuteWith(ctx, change, steps)
	executionEffects = execution.Effects
	if err != nil {
		return fail("metadata or attachments", err)
	}
	summary := UploadSummary{Linked: o.To, targets: links.subjects(), FileVerification: verification}
	return completedMediaUpload(ctx, summary, before, creation, steps, execution, outcome), nil
}

// uploadOriginal sends a new original, returning its stored native record
// with an unverified creation outcome until its bytes are checked.
func uploadOriginal(ctx context.Context, session *write.Session, change write.Change, snapshot *stagedfile.Snapshot, mime string) (resource.Object, planmodel.Outcome, error) {
	if err := ctx.Err(); err != nil {
		return nil, planmodel.Outcome{}, err
	}
	observe.Emit(ctx, observe.Event{Kind: "progress", Message: "Media: upload original file"})
	if err := session.Active(); err != nil {
		return nil, planmodel.Outcome{}, err
	}
	record, err := UploadStaged(ctx, session, change, snapshot, mime)
	if err != nil {
		return nil, planmodel.Outcome{}, err
	}
	return record, planmodel.Single(write.Receipt(write.Step{Type: resource.Media, After: record}, record, false)), nil
}

// mediaWorkflowFailure reports a failed stage after the media record exists,
// retaining its verified creation and any completed attachment effects.
func mediaWorkflowFailure(stage string, err error, outcome planmodel.Outcome, creation *planmodel.RecordEffect, effects []planmodel.RecordEffect, media resource.Object, file string) (write.Result, error) {
	handle := media.Str("handle")
	result := outcome
	var execution *write.OutcomeError
	if errors.As(err, &execution) {
		result = result.Add(execution.Result)
	}
	result = result.Failed()
	recovery := fmt.Sprintf("Resume media upload %q --resume %s with the same metadata and attachment flags", file, handle)
	result.Recovery = []string{recovery}
	command := "grmps media upload --resume=" + output.ShellWord(handle) + " -- " + output.ShellWord(file)
	result.RecoveryText = planmodel.RecoveryText{Instruction: recovery, Display: "Resume with " + command + " and the same metadata and attachment flags"}
	diff := write.ExecutionDiff(err)
	if creation != nil {
		_, diff = write.EffectResults(write.MergeEffects([]planmodel.RecordEffect{*creation}, effects))
	}
	var details output.Text
	if execution != nil {
		details = execution.Details
	}
	return write.Result{Outcome: result, Diff: diff}, &write.OutcomeError{Result: result, Diff: diff, Details: details, Err: fmt.Errorf("media %s (handle %s) exists; %s failed: %w; inspect and resume with media upload %q --resume %s", media.Str("gramps_id"), handle, stage, err, file, handle)}
}

// mediaWorkflowSteps plans the metadata update and the attachments that
// change anything. Attachment intents use the assigned handle and retain their
// pre-upload snapshots so intervening subject edits are conflicts.
func mediaWorkflowSteps(media resource.Object, o UploadOptions, citations []string, links mediaLinks) ([]write.Step, error) {
	after, err := resource.MediaMetadata(media, o.Title, o.Filename, o.OriginalURL, citations)
	if err != nil {
		return nil, err
	}
	handle := media.Str("handle")
	attachments, err := links.steps(handle)
	if err != nil {
		return nil, err
	}
	steps := []write.Step{}
	if len(resource.Changes(media, after)) > 0 {
		steps = append(steps, write.Step{Type: resource.Media, Before: media, After: after, Ref: handle})
	}
	for _, link := range attachments {
		if len(resource.Changes(link.Before, link.After)) > 0 {
			steps = append(steps, link)
		}
	}
	return steps, nil
}

// mediaUploadPlan is the metadata and attachments reviewed for one upload.
// before is nil and handle a placeholder until a new original is uploaded.
type mediaUploadPlan struct {
	citations     []string
	before, after resource.Object
	handle        string
	links         mediaLinks
}

func prepareMediaUpload(ctx context.Context, client *gramps.Client, o UploadOptions) (mediaUploadPlan, error) {
	plan := mediaUploadPlan{}
	lookup := resource.NewLookup(client)
	var err error
	plan.citations, err = lookup.Handles(ctx, resource.Citations, o.Citations)
	if err != nil {
		return plan, err
	}
	if o.Resume != "" {
		plan.before, err = lookup.Find(ctx, resource.Media, o.Resume)
		if err != nil {
			return plan, err
		}
		plan.handle = plan.before.Str("handle")
	} else {
		preview, err := write.Create(resource.Media, resource.Object{})
		if err != nil {
			return plan, err
		}
		plan.handle = preview.After.Str("handle")
	}
	plan.links, err = prepareMediaLinks(ctx, lookup, o.To, nil)
	if err != nil {
		return plan, err
	}
	if _, err := plan.links.steps(plan.handle); err != nil {
		return plan, err
	}
	placeholder := plan.before
	if placeholder == nil {
		placeholder = resource.Object{"handle": plan.handle}
	}
	plan.after, err = resource.MediaMetadata(placeholder, o.Title, o.Filename, o.OriginalURL, plan.citations)
	return plan, err
}

// createdMediaDiff reports a new media record once, as its creation.
func createdMediaDiff(media resource.Object, diff []planmodel.RecordDiff) []planmodel.RecordDiff {
	kind := resource.Media
	filtered := []planmodel.RecordDiff{}
	seenMedia := false
	for _, entry := range append([]planmodel.RecordDiff{write.Diff(kind, nil, media)}, diff...) {
		if entry.Type == kind.Singular && entry.Handle == media.Str("handle") {
			if seenMedia {
				continue
			}
			seenMedia = true
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

// UploadStaged returns the stored native record from the upload's transaction
// (gramps-web-api v3.26.1 api/resources/media.py:80-112). The handle is assigned by
// the server, so never retry an uncertain POST: report the local digest so
// the user can locate it before resuming.
func UploadStaged(ctx context.Context, session *write.Session, change write.Change, snapshot *stagedfile.Snapshot, mime string) (resource.Object, error) {
	resp, err := session.Send(ctx, change, gramps.Request{Method: "POST", Path: "media/", OpenBody: snapshot.OpenBody, ContentLength: snapshot.Original().Bytes, ContentType: mime})
	recovery := fmt.Sprintf("Inspect media before repeating upload (SHA256 %s)", snapshot.Original().SHA256)
	fail := func(record resource.Object, err error) (resource.Object, error) {
		return record, write.Unknown(resource.Media, record, recovery, err)
	}
	if err != nil {
		failure := fmt.Errorf("media upload failed: %w; inspect media before repeating upload (SHA256 %s)", err, snapshot.Original().SHA256)
		if !write.MayHaveCommitted(err) {
			return nil, write.Rejected(failure)
		}
		return fail(nil, failure)
	}
	// The response is the upload's transaction (gramps-web-api v3.26.1
	// api/resources/media.py:80-112).
	effects, err := write.TransactionEffects(resp.Body)
	if err != nil {
		return fail(nil, fmt.Errorf("media uploaded but its transaction is unusable: %w; inspect media before repeating upload (SHA256 %s)", err, snapshot.Original().SHA256))
	}
	var stored resource.Object
	for _, effect := range effects {
		if effect.Type != resource.Media || effect.Before != nil || effect.After == nil {
			continue
		}
		if stored != nil {
			return fail(nil, fmt.Errorf("upload reported multiple media; inspect changes before repeating upload"))
		}
		stored = effect.After
	}
	if stored == nil {
		return fail(nil, fmt.Errorf("upload did not report a media handle; inspect media before repeating upload (SHA256 %s)", snapshot.Original().SHA256))
	}
	return stored, nil
}

// readMediaOriginal hashes a dry-run original in place and snapshots the bytes
// an execution will send. The snapshot is nil for a dry run.
func readMediaOriginal(ctx context.Context, path string, dryRun bool) (resource.MediaOriginal, *stagedfile.Snapshot, error) {
	if dryRun {
		original, err := resource.InspectMedia(ctx, path, nil)
		return original, nil, err
	}
	snapshot, err := stagedfile.SnapshotFile(ctx, path, fileinput.FileDigest{}, "")
	if err != nil {
		return resource.MediaOriginal{}, nil, err
	}
	return snapshot.Original(), snapshot, nil
}

func uploadOriginalOptions(o UploadOptions, original resource.MediaOriginal) (UploadOptions, error) {
	if o.Title == "" {
		o.Title = o.Filename
	}
	if o.MIME == "" {
		o.MIME = original.MIME
	}
	mediaType, _, err := mime.ParseMediaType(o.MIME)
	if err != nil {
		return o, fmt.Errorf("invalid MIME type: %w", err)
	}
	o.MIME = mediaType
	return o, nil
}

func previewMediaUpload(o UploadOptions, original resource.MediaOriginal, plan mediaUploadPlan) (write.Result, error) {
	links, err := plan.links.steps(plan.handle)
	if err != nil {
		return write.Result{}, err
	}
	steps := append([]write.Step{{Type: resource.Media, Before: plan.before, After: plan.after}}, links...)
	preview, err := write.PreviewPlanned(steps, nil, "")
	if err != nil {
		return write.Result{}, err
	}
	upload := UploadFile{File: o.File, Bytes: original.Bytes, MIME: o.MIME, SHA256: original.SHA256, Resume: o.Resume}
	return write.Result{Value: UploadPreview{StepsPreview: preview, Upload: upload}}, nil
}

// UploadPreview is an upload's planned steps and the file it sends.
type UploadPreview struct {
	write.StepsPreview
	Upload UploadFile `json:"upload"`
}

func (v UploadPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Upload media")
	p.Fields(output.Field("File", v.Upload.File), output.Field("MIME type", v.Upload.MIME),
		output.Field("Bytes", v.Upload.Bytes), output.Field("SHA256", v.Upload.SHA256))
	p.Document(v.StepsPreview)
	return p.Err()
}

// UploadFile is the local file an upload sends and the media record it resumes, if any.
type UploadFile struct {
	File   string `json:"file"`
	Bytes  int64  `json:"bytes"`
	MIME   string `json:"mime"`
	SHA256 string `json:"sha256"`
	Resume string `json:"resume"`
}

func completedMediaUpload(ctx context.Context, summary UploadSummary, before resource.Object, creation *planmodel.RecordEffect, steps []write.Step, execution write.Execution, outcome planmodel.Outcome) write.Result {
	// The summary reads rendered fields; the stored metadata is the planned
	// update of the rendered record.
	stored, rendered := before, before
	if creation != nil {
		stored = creation.After
	}
	if len(steps) > 0 && steps[0].Type == resource.Media {
		stored, rendered = execution.Records[0], steps[0].After
	}
	outcome = outcome.Add(execution.Outcome)
	diff := execution.Diff
	if creation != nil {
		diff = createdMediaDiff(stored, diff)
	}
	observe.Emit(ctx, observe.Event{Kind: "progress", Message: "Media: workflow complete"})
	summary.RecordRef, summary.Detail = resource.RefOf(resource.Media, rendered), resource.Media.Summary().Detail(rendered)
	return write.Result{Value: summary, Record: stored, Outcome: outcome, Diff: diff}
}

// UploadSummary is the uploaded record, the check of its stored file against the local one, the --to records it was attached to and the rest of its summary.
type UploadSummary struct {
	resource.RecordRef
	FileVerification resource.FileVerification `json:"file_verification"`
	Linked           []string                  `json:"linked"`
	Detail           resource.Object           `json:",embed"`
	targets          []write.Subject
}

func (r UploadSummary) WriteText(w io.Writer) error {
	p := output.NewText(w)
	renderMediaFile(p, r.RecordRef, r.Detail, r.FileVerification)
	write.RenderLinkedSubjects(p, "Linked records", r.targets)
	return p.Err()
}

func renderMediaFile(p *output.Layout, ref resource.RecordRef, detail resource.Object, file resource.FileVerification) {
	p.Line(ref.TextLabel(), detail.Str("desc"), detail.Str("date"))
	p.Fields(output.Field("File", detail.Str("path")), output.Field("MIME type", detail.Str("mime")),
		output.Field("Original filename", detail.Str("original_filename")), output.Field("Original URL", detail.Str("original_url")),
		output.Field("Bytes", file.Bytes), output.Field("SHA256", file.SHA256), output.Field("File verified", file.Verified))
}
