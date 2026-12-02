package media

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/stagedfile"
	"github.com/Loufe/grmps/internal/write"
)

// replaceMediaOriginal replaces only native file fields. Callers authorize
// overwrite, hold the shared write lock and read before under it; the server
// keeps all evidence, references and other record metadata.
func replaceMediaOriginal(ctx context.Context, session *write.Session, before resource.Object, snapshot *stagedfile.Snapshot, options ReplaceOptions) (write.Result, error) {
	client, kind, missing := session.Client(), resource.Media, options.Missing
	backup := options.backup()
	step := write.Step{Type: kind, Before: before, After: before}
	checksum, err := nativeChecksum(ctx, snapshot)
	if err != nil {
		return write.Result{}, err
	}
	if missing && checksum != before.Str("checksum") {
		return write.Result{}, errors.New("--missing requires the exact original checksum; replacement needs --overwrite")
	}
	original := snapshot.Original()
	if checksum == before.Str("checksum") {
		verification, err := resource.VerifyMediaDigest(ctx, client, before.Str("handle"), original.FileDigest)
		if err == nil {
			result := write.NoChange(ReplaceSummary{RecordRef: resource.RefOf(kind, before), FileVerification: verification, ReplaceBackup: backup, Detail: kind.Summary().Detail(before)})
			result.Record = before
			return result, nil
		}
		if !missing || !resource.IsNotFound(err) {
			return write.Result{}, fmt.Errorf("existing checksum matches but original verification failed; use --missing only to restore an unavailable original: %w", err)
		}
	}
	query := url.Values{}
	if missing {
		query.Set("uploadmissing", "true")
	}
	path := "media/" + url.PathEscape(before.Str("handle")) + "/file"
	// The record read before replacement is recovery information.
	recovery := ReplaceFailure{PreviousRecord: before, ReplaceBackup: backup}
	rejected := func(err error) (write.Result, error) {
		refusal := write.Rejected(err)
		refusal.Details = recovery
		return write.Result{}, refusal
	}
	failure := func(err error) (write.Result, error) {
		unknown := write.Unknown(kind, before, "Inspect with "+output.Command("media get", nil, before.Str("handle"))+" and run media verify with the intended local file before repeating replacement", err)
		details := recovery
		details.Handle, details.ExpectedFile = before.Str("handle"), original.FileDigest
		details.PreviousFile = map[string]string{"path": before.Str("path"), "checksum": before.Str("checksum"), "mime": before.Str("mime")}
		unknown.Details = details
		return write.Result{}, unknown
	}
	// The server refuses the upload with 412 when the stored checksum no
	// longer matches If-Match (pinned gramps-web-api api/resources/file.py:115-118),
	// so the reviewed original cannot be replaced after a concurrent change.
	response, err := session.Send(ctx, write.Exempt(write.MediaFile), gramps.Request{Method: "PUT", Path: path, Query: query, OpenBody: snapshot.OpenBody, ContentLength: original.Bytes, ContentType: options.MIME, IfMatch: strconv.Quote(before.Str("checksum"))})
	var apiErr *gramps.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusPreconditionFailed {
		return rejected(fault.StaleReview(fmt.Errorf("media %s (handle %s) original changed since it was read; no replacement stored: %w", before.Str("gramps_id"), before.Str("handle"), err)))
	}
	if err != nil && !write.MayHaveCommitted(err) {
		return rejected(err)
	}
	ctx, cancel := write.VerificationContext(ctx)
	defer cancel()
	// Restoring a missing original leaves the record unchanged and returns an
	// empty response, so the file check below establishes it even when the
	// response was lost.
	stored := before
	if !missing {
		if err == nil {
			stored, err = replacedRecord(before, response.Body)
		}
		if err != nil {
			stored, err = resolveReplacement(ctx, client, before, checksum, err)
		}
		if err != nil {
			return failure(err)
		}
	}
	verification, err := resource.VerifyMediaDigest(ctx, client, before.Str("handle"), original.FileDigest)
	if err != nil {
		return failure(fmt.Errorf("replacement original verification failed: %w", err))
	}
	step.After = stored
	outcome := write.Written(step, stored)
	outcome.Affected[0].Changed = append(outcome.Affected[0].Changed, "original_file")
	diff := write.Diff(kind, before, stored)
	diff.Changes = append(diff.Changes, resource.Object{"field": "original_file", "from": map[string]any{"checksum": before.Str("checksum"), "missing": missing}, "to": verification})
	summary := ReplaceSummary{RecordRef: resource.RefOf(kind, stored), FileVerification: verification, ReplaceBackup: backup, Detail: kind.Summary().Detail(stored)}
	return write.Result{Value: summary, Record: stored, Diff: []planmodel.RecordDiff{diff}, Outcome: outcome}, nil
}

// nativeChecksum is the MD5 the native Gramps checksum protocol identifies an
// original by; verification uses SHA-256.
func nativeChecksum(ctx context.Context, snapshot *stagedfile.Snapshot) (string, error) {
	reader, err := snapshot.OpenBody()
	if err != nil {
		return "", err
	}
	digest := md5.New()
	_, hashErr := io.Copy(digest, fileinput.ContextReader(ctx, reader))
	if err := errors.Join(hashErr, reader.Close()); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// ReplaceSummary is the record whose original was replaced, the check of the stored file against the local one, with --backup where the previous original was saved, and the rest of its summary.
type ReplaceSummary struct {
	resource.RecordRef
	FileVerification resource.FileVerification `json:"file_verification"`
	*ReplaceBackup
	Detail resource.Object `json:",embed"`
}

func (r ReplaceSummary) WriteText(w io.Writer) error {
	p := output.NewText(w)
	renderMediaFile(p, r.RecordRef, r.Detail, r.FileVerification)
	if r.ReplaceBackup != nil {
		p.Fields(output.Field("Backup", r.Backup), output.Field("Backup metadata", r.Metadata))
	}
	return p.Err()
}

// ReplaceBackup is where --backup saved the previous original and its record.
type ReplaceBackup struct {
	Backup   string `json:"backup"`
	Metadata string `json:"backup_metadata"`
}

// ReplaceFailure is what a failed replacement leaves to recover with: the record read before it, the local backup and, when the server may have stored the file, the file sent and the original it replaced.
type ReplaceFailure struct {
	Handle         string               `json:"handle,omitempty"`
	ExpectedFile   fileinput.FileDigest `json:"expected_file,omitzero"`
	PreviousFile   map[string]string    `json:"previous_file,omitempty"`
	PreviousRecord resource.Object      `json:"previous_record"`
	*ReplaceBackup
}

func (r ReplaceFailure) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Previous media:", r.PreviousRecord.Str("gramps_id"), r.PreviousRecord.Str("desc"))
	p.Fields(output.Field("Previous file", r.PreviousRecord.Str("path")))
	if r.ReplaceBackup != nil {
		p.Fields(output.Field("Backup", r.Backup), output.Field("Backup metadata", r.Metadata))
	}
	if r.ExpectedFile.SHA256 != "" {
		p.Fields(output.Field("Replacement SHA256", r.ExpectedFile.SHA256))
	}
	return p.Err()
}

// replaceFields are the record fields a file replacement sets
// (pinned gramps-web-api api/resources/file.py:162-165), plain strings in both the
// native and rendered forms.
var replaceFields = []string{"checksum", "mime", "path", "change"}

// replacedRecord applies the stored file fields from the replacement's
// transaction to the rendered original.
func replacedRecord(before resource.Object, body []byte) (resource.Object, error) {
	effects, err := write.TransactionEffects(body)
	if err != nil {
		return nil, err
	}
	for _, effect := range effects {
		if effect.Type == resource.Media && effect.Handle == before.Str("handle") && effect.After != nil {
			stored, err := resource.Clone(before)
			if err != nil {
				return nil, err
			}
			for _, field := range replaceFields {
				stored[field] = effect.After[field]
			}
			return stored, nil
		}
	}
	return nil, errors.New("replacement transaction does not include the media record")
}

// resolveReplacement reads the record after a lost or unusable replacement
// response. A changed record with the new checksum can be verified against
// the file. The original record may still be visible before the write commits.
func resolveReplacement(ctx context.Context, client *gramps.Client, before resource.Object, checksum string, cause error) (resource.Object, error) {
	current, err := resource.Stored(ctx, client, resource.Media, before.Str("handle"))
	if err != nil {
		return nil, fmt.Errorf("media original replacement may have committed: %w; reading it failed: %w", cause, err)
	}
	if field, diffErr := write.SnapshotDifference(before, current, false); diffErr == nil && field == "" {
		return nil, fmt.Errorf("media original replacement may still commit: %w; the original record is still visible", cause)
	}
	if current.Str("checksum") != checksum {
		return nil, fmt.Errorf("media original replacement may have committed: %w; the record matches neither the original nor the replacement", cause)
	}
	return current, nil
}

// ReplaceOptions select the replacement.
type ReplaceOptions struct {
	Ref, File, MIME, Backup, Expect string
	Overwrite, Missing, DryRun      bool
}

func (options ReplaceOptions) Validate() error {
	if !options.Overwrite && !options.Missing && !options.DryRun {
		return errors.New("original replacement requires --overwrite or --missing")
	}
	if err := options.review().Validate(); err != nil {
		return err
	}
	if options.Missing && options.Backup != "" {
		return errors.New("--backup cannot save an absent original with --missing")
	}
	if options.MIME != "" {
		if _, _, err := mime.ParseMediaType(options.MIME); err != nil {
			return fmt.Errorf("invalid MIME type: %w", err)
		}
	}
	return nil
}

func Replace(ctx context.Context, runtime write.Runtime, options ReplaceOptions) (write.Result, error) {
	if err := options.Validate(); err != nil {
		return write.Result{}, fault.InvalidInput(err)
	}
	original, snapshot, err := readMediaOriginal(ctx, options.File, options.DryRun)
	if err != nil {
		return write.Result{}, err
	}
	if snapshot != nil {
		defer func() { _ = snapshot.Close() }()
	}
	if options.MIME == "" {
		options.MIME = original.MIME
	}
	options.MIME, _, err = mime.ParseMediaType(options.MIME)
	if err != nil {
		return write.Result{}, fmt.Errorf("invalid MIME type: %w", err)
	}
	// An apply reads the record under the write lock, before any backup or
	// upload, and replaces it only when it matches the review.
	return write.ReviewFlow[resource.Object, write.Result]{
		Prepare: func(ctx context.Context, client *gramps.Client) (resource.Object, string, error) {
			before, err := resource.NewLookup(client).Find(ctx, resource.Media, options.Ref)
			if err != nil {
				return nil, "", err
			}
			hash, err := mediaReplaceReviewHash(ctx, client, before, original, options)
			return before, hash, err
		},
		Stale: "media record or tree changed since review; no replacement sent",
		Preview: func(before resource.Object, hash string) (write.Result, error) {
			return write.Result{Value: ReplacePreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, Handle: before.Str("handle"), GrampsID: before.Str("gramps_id"), Title: resource.Media.Title(before), File: options.File, ExpectedFile: original.FileDigest, MIME: options.MIME, Missing: options.Missing, Backup: options.Backup}}, nil
		},
		Send: func(ctx context.Context, session *write.Session, before resource.Object) (write.Result, error) {
			return sendReplacement(ctx, session, before, snapshot, options)
		},
	}.Run(ctx, runtime, options.review())
}

// ReplacePreview is a replacement's dry run: the media record, the checked local file, the replacement mode and the --backup destination.
type ReplacePreview struct {
	write.PreviewHead
	Handle       string               `json:"handle"`
	GrampsID     string               `json:"gramps_id"`
	Title        string               `json:"title"`
	File         string               `json:"file"`
	ExpectedFile fileinput.FileDigest `json:"expected_file"`
	MIME         string               `json:"mime"`
	Missing      bool                 `json:"missing"`
	Backup       string               `json:"backup"`
}

func (v ReplacePreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Replace media", v.GrampsID, v.Title)
	p.Fields(output.Field("File", v.File), output.Field("MIME type", v.MIME),
		output.Field("Bytes", v.ExpectedFile.Bytes), output.Field("SHA256", v.ExpectedFile.SHA256),
		output.Field("Original missing", v.Missing), output.Field("Backup", v.Backup))
	v.RenderText(p)
	return p.Err()
}

// review binds the replacement to its dry run; only --overwrite, which
// replaces an existing original, needs the reviewed hash.
func (options ReplaceOptions) review() write.Review {
	return write.Review{Expect: options.Expect, DryRun: options.DryRun, Required: options.Overwrite, RequiredBy: "--overwrite"}
}

// sendReplacement backs up and replaces the original of a media record read
// under the session's lock.
func sendReplacement(ctx context.Context, session *write.Session, before resource.Object, snapshot *stagedfile.Snapshot, options ReplaceOptions) (write.Result, error) {
	if backup := options.backup(); backup != nil {
		if err := backupMediaOriginal(ctx, session.Client(), before, *backup); err != nil {
			return write.Result{}, err
		}
	}
	if err := session.Active(); err != nil {
		return write.Result{}, err
	}
	return replaceMediaOriginal(ctx, session, before, snapshot, options)
}

// backup names the files --backup saves, or nil without it.
func (options ReplaceOptions) backup() *ReplaceBackup {
	if options.Backup == "" {
		return nil
	}
	return &ReplaceBackup{Backup: options.Backup, Metadata: options.Backup + ".json"}
}

// mediaReplaceReviewHash binds a replacement review to the tree, the complete
// media record, the checked local file and the replacement mode. The local
// backup destination does not change the server and is not reviewed.
func mediaReplaceReviewHash(ctx context.Context, client *gramps.Client, before resource.Object, original resource.MediaOriginal, options ReplaceOptions) (string, error) {
	server, tree, err := endpoint.Binding(ctx, client)
	if err != nil {
		return "", err
	}
	return planmodel.Hash(map[string]any{"server": server, "tree": tree, "record": map[string]any(before), "bytes": original.Bytes, "sha256": original.SHA256, "mime": options.MIME, "missing": options.Missing})
}

func backupMediaOriginal(ctx context.Context, client *gramps.Client, before resource.Object, backup ReplaceBackup) error {
	metadata, err := resource.Encode(before)
	if err != nil {
		return err
	}
	if err := atomicfile.Create(backup.Metadata, atomicfile.Bytes(metadata)); err != nil {
		return err
	}
	if err := atomicfile.Create(backup.Backup, func(w io.Writer) error {
		digest := md5.New() // Native Gramps file checksum, checked before replacement.
		_, err := client.Do(ctx, gramps.Request{Method: "GET", Path: "media/" + url.PathEscape(before.Str("handle")) + "/file", Into: io.MultiWriter(w, digest)})
		if err == nil && before.Str("checksum") != "" && hex.EncodeToString(digest.Sum(nil)) != before.Str("checksum") {
			return errors.New("previous original bytes do not match the saved metadata checksum")
		}
		return err
	}); err != nil {
		return fmt.Errorf("metadata saved to %s, but original backup failed; no replacement sent: %w", backup.Metadata, err)
	}
	return nil
}
