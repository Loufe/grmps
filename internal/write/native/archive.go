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

	"golang.org/x/text/cases"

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
	query := url.Values{}
	catalog, err := resource.ReadCollection(ctx, client, "media/", query, 1000)
	if err != nil {
		return nil, nil, err
	}
	query.Set("filemissing", "true")
	missing, err := resource.ReadCollection(ctx, client, "media/", query, 1000)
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
	byChecksum := map[string]nativeArchiveEntry{}
	for _, entry := range entries {
		if _, found := byChecksum[entry.Checksum]; !found {
			byChecksum[entry.Checksum] = entry
		}
	}
	missingHandles := map[string]bool{}
	for _, handle := range plan.MissingBefore {
		missingHandles[handle] = true
	}
	missing, paths := []resource.Object{}, []string{}
	for _, before := range plan.MediaBefore {
		if missingHandles[before.Str("handle")] {
			missing = append(missing, before)
			if before.Str("checksum") == "" {
				paths = append(paths, before.Str("path"))
			}
		}
	}
	byPath, err := matchArchivePaths(paths, entries)
	if err != nil {
		return plan, err
	}
	unresolved, selected := []resource.Object{}, []archiveTargetSummary{}
	for _, before := range missing {
		entry, found := byChecksum[before.Str("checksum")]
		var match archiveMatch
		if before.Str("checksum") == "" {
			match, found = byPath[before.Str("path")]
			entry = match.entry
		}
		if !found {
			unresolved = append(unresolved, before)
			continue
		}
		target := ArchiveTarget{Before: before, Member: entry.Member, Checksum: entry.Checksum, Original: entry.Original, Path: match.path, PathMayStay: match.mayStay}
		plan.Media = append(plan.Media, target)
		selected = append(selected, archiveTargetSummary{Handle: before.Str("handle"), GrampsID: before["gramps_id"], Member: entry.Member, Original: entry.Original, ChecksumBefore: before.Str("checksum"), ChecksumAfter: entry.Checksum, PathAfter: target.Path, PathMayStay: target.PathMayStay})
	}
	// The summary is saved as decoded JSON, as a loaded plan holds it.
	plan.Summary, err = resource.ObjectOf(archiveSummary{ArchiveFiles: len(entries), MissingBefore: len(plan.MissingBefore), RestorableRecords: len(plan.Media), Targets: selected, UnresolvedRecords: unresolved, UnresolvedCount: len(unresolved)})
	return plan, err
}

// archiveMatch is the archive entry the server restores a path's record
// from, and the path it then stores: the member's name for a match by file
// name, "" when the path stays. mayStay marks a path naming the member with
// backslashes as separators, which a release reading them so keeps.
type archiveMatch struct {
	entry   nativeArchiveEntry
	path    string
	mayStay bool
}

// matchArchivePaths maps the paths of missing media records without a
// checksum to the archive entries the server restores them from, under both
// rules the pinned minor's releases follow, which differ in reading
// backslashes as separators (docs/design.md#server-gaps). It refuses a path
// the two rules match to different entries.
func matchArchivePaths(paths []string, entries []nativeArchiveEntry) (map[string]archiveMatch, error) {
	paths = slices.Compact(slices.Sorted(slices.Values(paths)))
	literal, separated := matchArchiveMembers(paths, entries, false), matchArchiveMembers(paths, entries, true)
	matches := map[string]archiveMatch{}
	for _, path := range paths {
		entry, found := literal[path]
		if other, also := separated[path]; found != also || entry.Member != other.Member {
			return nil, fault.Ambiguous(fmt.Errorf("media path %q matches different archive members depending on whether the server reads backslashes as separators; first change its backslashes to forward slashes with media edit --set path=PATH, or for the whole tree with Gramps desktop's Tools > Utilities > Media Manager, \"Replace substrings in the path\", before uploading it again", path))
		}
		if !found {
			continue
		}
		match := archiveMatch{entry: entry}
		if entry.Member != path {
			match.path = entry.Member
			match.mayStay = entry.Member == separatedPath(path)
		}
		matches[path] = match
	}
	return matches, nil
}

// matchArchiveMembers maps paths to the entries the server restores them
// from: the entry whose name equals the path, with backslashes read as
// separators when separated, or else the one unclaimed entry with the path's
// file name, ignoring case, when no other unmatched path has that file name
// (api/media_importer.py:53-80). inspectNativeArchive refuses the duplicate
// and unsafe member names the server ignores.
func matchArchiveMembers(paths []string, entries []nativeArchiveEntry, separated bool) map[string]nativeArchiveEntry {
	byMember := map[string]nativeArchiveEntry{}
	for _, entry := range entries {
		byMember[entry.Member] = entry
	}
	matches, claimed := map[string]nativeArchiveEntry{}, map[string]bool{}
	for _, path := range paths {
		name := path
		if separated {
			name = separatedPath(path)
		}
		if entry, found := byMember[name]; found {
			matches[path], claimed[entry.Member] = entry, true
		}
	}
	byName, unmatched := map[string][]nativeArchiveEntry{}, map[string][]string{}
	for _, entry := range entries {
		if !claimed[entry.Member] {
			byName[mediaFileName(entry.Member)] = append(byName[mediaFileName(entry.Member)], entry)
		}
	}
	for _, path := range paths {
		if _, found := matches[path]; !found {
			unmatched[mediaFileName(path)] = append(unmatched[mediaFileName(path)], path)
		}
	}
	for name, paths := range unmatched {
		if name != "" && len(paths) == 1 && len(byName[name]) == 1 {
			matches[paths[0]] = byName[name][0]
		}
	}
	return matches
}

// separatedPath reads a path's backslashes as separators.
func separatedPath(path string) string { return strings.ReplaceAll(path, `\`, "/") }

// mediaFileName takes the last component using either separator and folds
// its case like Python's str.casefold (api/media_importer.py:33-40).
func mediaFileName(path string) string {
	return cases.Fold().String(path[strings.LastIndexAny(path, `/\`)+1:])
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
	// PathAfter is the member's name, set for a match by file name, which
	// the server stores as the record's path. PathMayStay marks a server
	// release that may keep the path instead, as it names the member with
	// backslashes as separators.
	PathAfter   string `json:"path_after,omitempty"`
	PathMayStay bool   `json:"path_may_stay,omitempty"`
}

// archiveVerification is a verified archive import: that the media metadata is unchanged, each restored record with its original's verification, the file-name matches the server skipped and the records still missing an original.
type archiveVerification struct {
	MetadataVerified      bool                   `json:"metadata_verified"`
	VerifiedRecords       int                    `json:"verified_records"`
	VerifiedMedia         []archiveVerifiedMedia `json:"verified_media"`
	SkippedRecords        []string               `json:"skipped_records"`
	RemainingMissingCount int                    `json:"remaining_missing_count"`
	RemainingMissing      []string               `json:"remaining_missing"`
}

// archiveVerifiedMedia is a restored media record and its original's verification.
type archiveVerifiedMedia struct {
	Handle           string                    `json:"handle"`
	GrampsID         any                       `json:"gramps_id"`
	FileVerification resource.FileVerification `json:"file_verification"`
}

// verifyNativeArchive checks the media catalog against the plan after the
// job reported result. A file-name match may also be left unchanged and
// missing: with local storage the server skips one whose path holds, or
// another match is storing, a different file (api/media_importer.py:213-245),
// which the CLI cannot see; an upload failure leaves it the same way, so the
// job must report none.
func verifyNativeArchive(ctx context.Context, client *gramps.Client, plan ImportPlan, result any) (*archiveVerification, error) {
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
	stillMissing := map[string]bool{}
	for _, handle := range missing {
		stillMissing[handle] = true
	}
	skipped, skippedHandles := []string{}, map[string]bool{}
	for i, before := range plan.MediaBefore {
		expected, err := resource.Clone(before)
		if err != nil {
			return nil, err
		}
		handle := before.Str("handle")
		target, found := targets[handle]
		if found && expected.Str("checksum") == "" {
			expected["checksum"] = target.Checksum
		}
		if found && target.Path != "" {
			if !target.PathMayStay || catalog[i].Str("path") != before.Str("path") {
				expected["path"] = target.Path
			}
			if unchanged, err := write.SnapshotDifference(before, catalog[i], true); err == nil && unchanged == "" && stillMissing[handle] {
				skipped, skippedHandles[handle] = append(skipped, handle), true
				continue
			}
		}
		field, err := write.SnapshotDifference(expected, catalog[i], true)
		if err != nil {
			return nil, err
		}
		if field != "" {
			return nil, fmt.Errorf("native media %s metadata differs after import (field %s)", handle, resource.Media.Kind().FieldLabel(field))
		}
	}
	if failures := archiveUploadFailures(result); len(skipped) > 0 && failures != "" && failures != "0" {
		return nil, fmt.Errorf("the archive job reported %s failed uploads, so skipped media %s may have failed", failures, strings.Join(skipped, ", "))
	}
	verified := []archiveVerifiedMedia{}
	for _, target := range plan.Media {
		handle := target.Before.Str("handle")
		if skippedHandles[handle] {
			continue
		}
		if stillMissing[handle] {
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
	return &archiveVerification{MetadataVerified: true, VerifiedRecords: len(verified), VerifiedMedia: verified, SkippedRecords: skipped, RemainingMissingCount: len(missing), RemainingMissing: missing}, nil
}

// archiveUploadFailures is the failures count of an archive job's result
// (api/media_importer.py:334-350), empty when the result does not report one.
func archiveUploadFailures(result any) string {
	object, err := resource.ObjectOf(result)
	if err != nil {
		return ""
	}
	return object.Str("failures")
}
