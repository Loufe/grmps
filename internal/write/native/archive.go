package native

import (
	"archive/zip"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"reflect"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/stagedfile"
	"github.com/Loufe/grmps/internal/write"
)

type nativeArchiveEntry struct {
	Member, Checksum string
	Original         fileinput.FileDigest
}

func inspectNativeArchive(ctx context.Context, snapshot *stagedfile.Snapshot) ([]nativeArchiveEntry, error) {
	archive, err := zip.NewReader(snapshot.Section(), snapshot.Original().Bytes)
	if err != nil {
		return nil, errors.New("media import requires a valid ZIP archive")
	}
	entries := []nativeArchiveEntry{}
	names := map[string]bool{}
	checksums := map[string]string{}
	for _, file := range archive.File {
		if file.FileInfo().IsDir() {
			continue
		}
		name := file.Name
		if !file.Mode().IsRegular() || name == "" || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\\x00\r\n:") || path.Clean(name) != name || name == "." || name == ".." || strings.HasPrefix(name, "../") || names[name] {
			return nil, fmt.Errorf("archive entry %q must be a unique regular file with an unambiguous relative POSIX path", name)
		}
		names[name] = true
		reader, err := file.Open()
		if err != nil {
			return nil, err
		}
		native := md5.New() // Native archive association protocol; verify SHA256.
		exact := sha256.New()
		bytes, copyErr := io.Copy(io.MultiWriter(native, exact), fileinput.ContextReader(ctx, reader))
		if err := errors.Join(copyErr, reader.Close()); err != nil {
			return nil, fmt.Errorf("archive member %q failed integrity validation: %w", name, err)
		}
		if uint64(bytes) != file.UncompressedSize64 {
			return nil, errors.New("archive member length differs from its ZIP directory")
		}
		checksum, digest := hex.EncodeToString(native.Sum(nil)), hex.EncodeToString(exact.Sum(nil))
		if previous, exists := checksums[checksum]; exists && previous != digest {
			return nil, errors.New("different archive bytes share one native MD5 checksum; native matching cannot safely distinguish them")
		}
		checksums[checksum] = digest
		entries = append(entries, nativeArchiveEntry{Member: name, Checksum: checksum, Original: fileinput.FileDigest{Bytes: bytes, SHA256: digest}})
	}
	return entries, nil
}

func nativeMediaCatalog(ctx context.Context, client *gramps.Client) ([]resource.Object, []string, error) {
	query := url.Values{"pagesize": {"1000"}}
	catalog, err := resource.ReadCollection(ctx, client, "media/", query)
	if err != nil {
		return nil, nil, err
	}
	query.Set("filemissing", "true")
	missing, err := resource.ReadCollection(ctx, client, "media/", query)
	if err != nil {
		return nil, nil, err
	}
	if !catalog.Complete || !missing.Complete {
		return nil, nil, errors.New("native media inspection was incomplete")
	}
	slices.SortFunc(catalog.Records, func(a, b resource.Object) int { return strings.Compare(a.Str("handle"), b.Str("handle")) })
	byHandle := map[string]resource.Object{}
	for _, record := range catalog.Records {
		byHandle[record.Str("handle")] = record
	}
	handles := []string{}
	for _, record := range missing.Records {
		before, found := byHandle[record.Str("handle")]
		if !found {
			return nil, nil, fault.Conflict(errors.New("native media catalog changed during missing-file inspection; retry"))
		}
		field, err := write.SnapshotDifference(before, record, false)
		if err != nil {
			return nil, nil, err
		}
		if field != "" {
			return nil, nil, fault.Conflict(errors.New("native media record changed during missing-file inspection; retry"))
		}
		handles = append(handles, record.Str("handle"))
	}
	slices.Sort(handles)
	return catalog.Records, handles, nil
}

func prepareNativeArchive(ctx context.Context, client *gramps.Client, input ImportInput, snapshot *stagedfile.Snapshot) (ImportPlan, error) {
	plan := ImportPlan{Input: input, Original: snapshot.Original().FileDigest}
	var err error
	plan.Identity, err = nativeImportIdentity(ctx, client, input)
	if err != nil {
		return plan, err
	}
	entries, err := inspectNativeArchive(ctx, snapshot)
	if err != nil {
		return plan, err
	}
	plan.MediaBefore, plan.MissingBefore, err = nativeMediaCatalog(ctx, client)
	if err != nil {
		return plan, err
	}
	byPath, byChecksum := map[string]nativeArchiveEntry{}, map[string]nativeArchiveEntry{}
	for _, entry := range entries {
		byPath[entry.Member] = entry
		if _, found := byChecksum[entry.Checksum]; !found {
			byChecksum[entry.Checksum] = entry
		}
	}
	unresolved, selected := []resource.Object{}, []archiveTargetSummary{}
	missingHandles := map[string]bool{}
	for _, handle := range plan.MissingBefore {
		missingHandles[handle] = true
	}
	for _, before := range plan.MediaBefore {
		if !missingHandles[before.Str("handle")] {
			continue
		}
		entry, found := byChecksum[before.Str("checksum")]
		if before.Str("checksum") == "" {
			entry, found = byPath[before.Str("path")]
		}
		if !found {
			unresolved = append(unresolved, before)
			continue
		}
		target := ArchiveTarget{Before: before, Member: entry.Member, Checksum: entry.Checksum, Original: entry.Original}
		plan.Media = append(plan.Media, target)
		selected = append(selected, archiveTargetSummary{Handle: before.Str("handle"), GrampsID: before["gramps_id"], Member: entry.Member, Original: entry.Original, ChecksumBefore: before.Str("checksum"), ChecksumAfter: entry.Checksum})
	}
	// The summary is saved as decoded JSON, as a loaded plan holds it.
	plan.Summary, err = resource.ObjectOf(archiveSummary{ArchiveFiles: len(entries), MissingBefore: len(plan.MissingBefore), RestorableRecords: len(plan.Media), Targets: selected, UnresolvedRecords: unresolved, UnresolvedCount: len(unresolved)})
	return plan, err
}

// archiveSummary is a media archive import's review: the archive's files, how many media records lacked an original before it, those it restores and how, and those it cannot.
type archiveSummary struct {
	ArchiveFiles      int                    `json:"archive_files"`
	MissingBefore     int                    `json:"missing_before"`
	RestorableRecords int                    `json:"restorable_records"`
	Targets           []archiveTargetSummary `json:"targets"`
	UnresolvedRecords []resource.Object      `json:"unresolved_records"`
	UnresolvedCount   int                    `json:"unresolved_count"`
}

// archiveTargetSummary is a media record an archive import restores: the record, the archive member and its digest, and the record's checksum before and after.
type archiveTargetSummary struct {
	Handle         string               `json:"handle"`
	GrampsID       any                  `json:"gramps_id"`
	Member         string               `json:"member"`
	Original       fileinput.FileDigest `json:"original"`
	ChecksumBefore string               `json:"checksum_before"`
	ChecksumAfter  string               `json:"checksum_after"`
}

// archiveVerification is a verified archive import: that the media metadata is unchanged, each restored record with its original's verification, and the records still missing an original.
type archiveVerification struct {
	MetadataVerified      bool                   `json:"metadata_verified"`
	VerifiedRecords       int                    `json:"verified_records"`
	VerifiedMedia         []archiveVerifiedMedia `json:"verified_media"`
	RemainingMissingCount int                    `json:"remaining_missing_count"`
	RemainingMissing      []string               `json:"remaining_missing"`
}

// archiveVerifiedMedia is a restored media record and its original's verification.
type archiveVerifiedMedia struct {
	Handle           string                    `json:"handle"`
	GrampsID         any                       `json:"gramps_id"`
	FileVerification resource.FileVerification `json:"file_verification"`
}

func verifyNativeArchive(ctx context.Context, client *gramps.Client, plan ImportPlan) (*archiveVerification, error) {
	catalog, missing, err := nativeMediaCatalog(ctx, client)
	if err != nil {
		return nil, err
	}
	if len(catalog) != len(plan.MediaBefore) {
		return nil, errors.New("native media records were added or deleted during archive import")
	}
	targets := map[string]ArchiveTarget{}
	for _, target := range plan.Media {
		targets[target.Before.Str("handle")] = target
	}
	for i, before := range plan.MediaBefore {
		expected, err := resource.Clone(before)
		if err != nil {
			return nil, err
		}
		if target, found := targets[before.Str("handle")]; found && expected.Str("checksum") == "" {
			expected["checksum"] = target.Checksum
		}
		field, err := write.SnapshotDifference(expected, catalog[i], true)
		if err != nil {
			return nil, err
		}
		if field != "" {
			return nil, fmt.Errorf("native media %s metadata differs after import (field %s)", before.Str("handle"), field)
		}
	}
	verified := []archiveVerifiedMedia{}
	for _, target := range plan.Media {
		handle := target.Before.Str("handle")
		if slices.Contains(missing, handle) {
			return nil, fmt.Errorf("native media %s is still missing after import", handle)
		}
		original, err := resource.VerifyMediaDigest(ctx, client, handle, target.Original)
		if err != nil {
			return nil, err
		}
		verified = append(verified, archiveVerifiedMedia{Handle: handle, GrampsID: target.Before["gramps_id"], FileVerification: original})
	}
	after, missingAfter, err := nativeMediaCatalog(ctx, client)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(catalog, after) || !slices.Equal(missing, missingAfter) {
		return nil, fault.Conflict(errors.New("native media metadata or missing files changed during original-byte verification"))
	}
	return &archiveVerification{MetadataVerified: true, VerifiedRecords: len(verified), VerifiedMedia: verified, RemainingMissingCount: len(missing), RemainingMissing: missing}, nil
}
