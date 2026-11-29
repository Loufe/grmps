package reconcile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/stagedfile"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/media"
)

func inspectSavedUpload(ctx context.Context, u planmodel.SavedUpload) (fileinput.FileDigest, error) {
	original, err := resource.InspectMedia(ctx, u.File, nil)
	if err != nil {
		return fileinput.FileDigest{}, err
	}
	if original.Bytes != u.Bytes || original.SHA256 != u.SHA256 {
		return fileinput.FileDigest{}, fault.StaleReview(fmt.Errorf("media file %s changed since preparation", u.File))
	}
	return original.FileDigest, nil
}

func applyUploads(ctx context.Context, w writer, path string, plan planmodel.Reconciliation, files planFiles) (planmodel.Reconciliation, error) {
	if len(plan.Uploads) == 0 {
		return plan, nil
	}
	defer observe.StartPhase(ctx, "originals")()
	// Stage and check every original before the first upload. Later edits to
	// the source paths cannot invalidate bytes already approved for sending.
	observe.Emit(ctx, observe.Event{Kind: "progress", Message: fmt.Sprintf("Check and stage %d originals before uploading", len(plan.Uploads))})
	snapshots := make([]*stagedfile.Snapshot, len(plan.Uploads))
	defer func() {
		for _, snapshot := range snapshots {
			if snapshot != nil {
				_ = snapshot.Close()
			}
		}
	}()
	if files.stagingDirectory != "" {
		if err := os.MkdirAll(files.stagingDirectory, 0o700); err != nil {
			return plan, err
		}
	}
	for i, u := range plan.Uploads {
		if u.Verified {
			continue
		}
		snapshot, err := stagedfile.SnapshotFile(ctx, u.File, fileinput.FileDigest{Bytes: u.Bytes, SHA256: u.SHA256}, files.stagingDirectory)
		if err != nil {
			return plan, err
		}
		snapshots[i] = snapshot
	}
	if err := checkExistingUploads(ctx, w.client(), plan.Uploads, snapshots); err != nil {
		return plan, err
	}
	for i := range plan.Uploads {
		if plan.Uploads[i].Verified {
			continue
		}
		observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "originals", Current: i + 1, Total: len(plan.Uploads), Message: fmt.Sprintf("Original %d/%d: check upload", i+1, len(plan.Uploads))})
		if plan.Uploads[i].Handle == "" {
			if err := sendUpload(ctx, w, path, plan, i, snapshots[i], files); err != nil {
				return plan, err
			}
		}
		if err := bindVerifiedUpload(ctx, w.client(), path, &plan, i, files); err != nil {
			return plan, err
		}
		observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "originals", Current: i + 1, Total: len(plan.Uploads), Final: i+1 == len(plan.Uploads), Message: fmt.Sprintf("Original %d/%d verified and saved", i+1, len(plan.Uploads))})
	}
	return plan, nil
}

// checkExistingUploads verifies every existing server original before the
// first mutation, using immutable staged bytes. Completed uploads retain their
// durable verification; an explicit reconcile check audits their bytes again.
func checkExistingUploads(ctx context.Context, client *gramps.Client, uploads []planmodel.SavedUpload, snapshots []*stagedfile.Snapshot) error {
	for i, u := range uploads {
		if u.Verified {
			continue
		}
		if u.Sent && u.Handle == "" {
			return fmt.Errorf("upload %s is uncertain; use reconcile recover-media before resuming", u.Placeholder)
		}
		if u.Handle != "" {
			observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "originals", Current: i + 1, Total: len(uploads), Message: fmt.Sprintf("Original %d/%d: check existing server bytes", i+1, len(uploads))})
			if _, err := resource.VerifyMediaDigest(ctx, client, u.Handle, snapshots[i].Original().FileDigest); err != nil {
				return err
			}
		}
	}
	return nil
}

// sendUpload durably records the upload intent, uploads the staged original
// and verifies the server bytes, saving the handle even when that check fails.
func sendUpload(ctx context.Context, w writer, path string, plan planmodel.Reconciliation, i int, snapshot *stagedfile.Snapshot, files planFiles) error {
	u := &plan.Uploads[i]
	u.Sent = true
	if err := saveReconciliation(ctx, path, plan, files); err != nil {
		u.Sent = false // No upload was dispatched when its intent could not be saved.
		return err
	}
	// The upload returns the native record; binding reads its rendered form.
	record, err := media.UploadStaged(ctx, w.session, w.change, snapshot, u.MIME)
	if record.Str("handle") != "" {
		u.Handle = record.Str("handle")
	}
	if err != nil {
		if u.Handle == "" && !write.MayHaveCommitted(err) {
			u.Sent = false
		}
		if saveErr := checkpointReconciliation(ctx, path, plan, files); saveErr != nil {
			return errors.Join(err, fmt.Errorf("save upload progress: %w", saveErr))
		}
		return err
	}
	if err := checkpointReconciliation(ctx, path, plan, files); err != nil {
		return err
	}
	observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "originals", Current: i + 1, Total: len(plan.Uploads), Message: fmt.Sprintf("Original %d/%d: verify server bytes", i+1, len(plan.Uploads))})
	_, err = resource.VerifyMediaDigest(ctx, w.client(), u.Handle, snapshot.Original().FileDigest)
	return err
}

// bindVerifiedUpload reads the uploaded original's rendered record, which the
// plan's media steps edit, checks its MIME type and binds its handle into
// those steps.
func bindVerifiedUpload(ctx context.Context, client *gramps.Client, path string, plan *planmodel.Reconciliation, i int, files planFiles) error {
	u := &plan.Uploads[i]
	if u.Original == nil {
		original, err := resource.Stored(ctx, client, resource.Media, u.Handle)
		if err != nil {
			return err
		}
		u.Original = original
	}
	if u.Original.Str("mime") != u.MIME {
		return fmt.Errorf("uploaded media MIME differs from planned MIME")
	}
	if err := bindUpload(plan, i); err != nil {
		return err
	}
	plan.Uploads[i].Verified = true
	return checkpointReconciliation(ctx, path, *plan, files)
}

// uploadResults includes new dispatches even when their identity or bytes could
// not be verified. Previously saved uploads belong to earlier invocations.
func uploadResults(before, after []planmodel.SavedUpload) planmodel.Outcome {
	records := []planmodel.Outcome{}
	for i, upload := range after {
		previous := before[i]
		if previous.Sent == upload.Sent && previous.Handle == upload.Handle && previous.Verified == upload.Verified || !upload.Sent {
			continue
		}
		record := planmodel.Record{Type: "media", Handle: upload.Handle, GrampsID: upload.Original.Str("gramps_id"), Outcome: planmodel.Uncertain, Verified: upload.Verified}
		if upload.Verified {
			record = write.Receipt(write.Step{Type: resource.Media, After: upload.Original}, upload.Original, true)
		}
		records = append(records, planmodel.Single(record))
	}
	return write.Unchanged().Add(records...)
}

func bindUpload(plan *planmodel.Reconciliation, index int) error {
	u := plan.Uploads[index]
	for i := range plan.Steps {
		step := &plan.Steps[i]
		if step.Type == resource.Media && step.After.Str("handle") == u.Placeholder {
			after, err := resource.Clone(u.Original)
			if err != nil {
				return err
			}
			for key, value := range step.After {
				if key != "handle" && key != "_class" {
					after[key] = value
				}
			}
			step.Before = u.Original
			step.After = after
		}
		root, err := schema.Record(step.Type.Kind())
		if err != nil {
			return err
		}
		// The pinned schema holds media references only in a record's own
		// media_list. Unfamiliar metadata cannot acquire reference semantics
		// merely by using names such as handle or media_list.
		if root.Properties["media_list"] == nil {
			continue
		}
		for _, ref := range resource.List(step.After["media_list"]) {
			if ref["ref"] == u.Placeholder {
				ref["ref"] = u.Handle
			}
		}
	}
	for key, result := range plan.Results {
		if result.Type == "media" && result.Handle == u.Placeholder {
			result.Handle = u.Handle
			result.GrampsID = u.Original.Str("gramps_id")
			plan.Results[key] = result
		}
	}
	return nil
}

func recoverMedia(ctx context.Context, client *gramps.Client, path, placeholder, ref string) (planmodel.Reconciliation, error) {
	plan, err := Load(ctx, path)
	if err != nil {
		return plan, err
	}
	if err := checkReconciliationBinding(ctx, client, plan); err != nil {
		return plan, err
	}
	i := slices.IndexFunc(plan.Uploads, func(u planmodel.SavedUpload) bool { return u.Placeholder == placeholder })
	if i < 0 {
		return plan, fmt.Errorf("unknown upload placeholder")
	}
	u := &plan.Uploads[i]
	if !u.Sent || u.Verified || u.Handle != "" {
		return plan, fmt.Errorf("upload is not awaiting an uncertain-handle recovery")
	}
	record, err := resource.NewLookup(client).Find(ctx, resource.Media, ref)
	if err != nil {
		return plan, err
	}
	for j, other := range plan.Uploads {
		if j != i && other.Handle == record.Str("handle") {
			return plan, fmt.Errorf("media handle %s is already bound to upload %s", other.Handle, other.Placeholder)
		}
	}
	original, err := inspectSavedUpload(ctx, *u)
	if err != nil {
		return plan, err
	}
	if _, err := resource.VerifyMediaDigest(ctx, client, record.Str("handle"), original); err != nil {
		return plan, err
	}
	u.Handle = record.Str("handle")
	u.Original = record
	return plan, checkpointReconciliation(ctx, path, plan, planFiles{})
}

// RecoverMedia binds an uncertain upload to the media record it created and
// saves the plan under the write lock, without uploading again.
func RecoverMedia(ctx context.Context, r write.Runtime, path, placeholder, ref string) (planmodel.Reconciliation, error) {
	session, err := acquirePlan(ctx, r, path)
	if err != nil {
		return planmodel.Reconciliation{}, err
	}
	defer session.Close()
	if err := session.Active(); err != nil {
		return planmodel.Reconciliation{}, err
	}
	return recoverMedia(ctx, session.Client(), path, placeholder, ref)
}
