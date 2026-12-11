package backup

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/resource"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// HandleDirectory holds originals whose server path cannot be kept, named by
// media handle. Server paths inside it are never kept, so the two namespaces
// cannot collide.
const HandleDirectory = "_by-handle"

type MirrorOptions struct {
	Directory string
	Prune     bool
}

type MirrorFailure struct {
	Handle   string `json:"handle"`
	GrampsID string `json:"gramps_id"`
	File     string `json:"file"`
	Error    string `json:"error"`
	cause    error
}

type MirrorResult struct {
	Directory    string   `json:"directory"`
	MediaRecords int      `json:"media_records"`
	Files        int      `json:"files"`
	Unchanged    int      `json:"unchanged"`
	Downloaded   []string `json:"downloaded"`
	// Unverified files were downloaded without a server checksum to check.
	Unverified    []string        `json:"unverified"`
	NamedByHandle []string        `json:"named_by_handle"`
	Pruned        []string        `json:"pruned"`
	Failures      []MirrorFailure `json:"failures"`
	Complete      bool            `json:"complete"`
}

// mirrorFile is one local original. Records that share a server path and
// known checksum share one file, downloaded through the first handle.
type mirrorFile struct {
	Name, Handle, GrampsID, Checksum string
	Problem                          string
	ByHandle                         bool
}

// MirrorMedia downloads every media original that is missing locally or whose
// MD5 differs from the media record's native checksum, verifying the bytes
// before atomically replacing the local file. Prune removes other files.
func MirrorMedia(ctx context.Context, client *gramps.Client, options MirrorOptions) (MirrorResult, error) {
	result := MirrorResult{Directory: options.Directory, Downloaded: []string{}, Unverified: []string{}, NamedByHandle: []string{}, Pruned: []string{}, Failures: []MirrorFailure{}}
	page, err := resource.ReadCollection(ctx, client, "media/", url.Values{"keys": {"handle,gramps_id,path,checksum"}}, 1000)
	if err != nil {
		return result, fmt.Errorf("list media records: %w", err)
	}
	if !page.Complete {
		return result, errors.New("the media record listing was incomplete")
	}
	files := mirrorLayout(page.Records)
	result.MediaRecords, result.Files = len(page.Records), len(files)
	if err := atomicfile.MkdirAll(options.Directory, 0700); err != nil {
		return result, fmt.Errorf("create mirror directory: %w", err)
	}
	root, err := os.OpenRoot(options.Directory)
	if err != nil {
		return result, err
	}
	defer func() { _ = root.Close() }()
	keep := map[string]string{}
	for i, file := range files {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "backup_media", Current: i + 1, Total: len(files), Message: fmt.Sprintf("Mirror media original %d/%d", i+1, len(files))})
		keep[foldName(file.Name)] = file.Name
		if file.ByHandle {
			result.NamedByHandle = append(result.NamedByHandle, file.Name)
		}
		status, err := mirrorOriginal(ctx, client, root, file)
		switch {
		case err != nil:
			result.Failures = append(result.Failures, MirrorFailure{Handle: file.Handle, GrampsID: file.GrampsID, File: file.Name, Error: err.Error(), cause: err})
		case status == "unchanged":
			result.Unchanged++
		case status == "unverified":
			result.Unverified = append(result.Unverified, file.Name)
			fallthrough
		default:
			result.Downloaded = append(result.Downloaded, file.Name)
		}
	}
	if len(result.Failures) != 0 {
		return result, fmt.Errorf("%d media originals could not be mirrored; inspect failures", len(result.Failures))
	}
	if options.Prune {
		if result.Pruned, err = pruneMirror(ctx, root, keep); err != nil {
			return result, fmt.Errorf("prune mirror: %w", err)
		}
	}
	result.Complete = true
	return result, nil
}

// mirrorOriginal reports unchanged when the local MD5 matches the server
// checksum; otherwise it downloads and verifies the original.
func mirrorOriginal(ctx context.Context, client *gramps.Client, root *os.Root, file mirrorFile) (string, error) {
	if file.Problem != "" {
		return "", errors.New(file.Problem)
	}
	name := filepath.FromSlash(file.Name)
	info, err := root.Lstat(name)
	switch {
	case err == nil && !info.Mode().IsRegular():
		return "", fmt.Errorf("local %s is not a regular file", file.Name)
	case err == nil && file.Checksum != "":
		local, err := rootMD5(ctx, root, name)
		if err != nil {
			return "", err
		}
		if local == file.Checksum {
			return "unchanged", nil
		}
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "", err
	}
	err = atomicfile.ReplaceInRoot(root, name, func(w io.Writer) error {
		digest := md5.New()
		if _, err := client.Do(ctx, gramps.Request{Method: "GET", Path: "media/" + url.PathEscape(file.Handle) + "/file", Into: io.MultiWriter(w, digest)}); err != nil {
			return fmt.Errorf("download original: %w", err)
		}
		if got := hex.EncodeToString(digest.Sum(nil)); file.Checksum != "" && got != file.Checksum {
			return fmt.Errorf("downloaded original has MD5 %s but the media record's checksum is %s; the local file was left unchanged", got, file.Checksum)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if file.Checksum == "" {
		return "unverified", nil
	}
	return "downloaded", nil
}

func rootMD5(ctx context.Context, root *os.Root, name string) (string, error) {
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	digest := md5.New()
	if _, err := io.Copy(digest, fileinput.ContextReader(ctx, f)); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// mirrorLayout keeps a record's server path when it is a safe relative path
// whose case- and Unicode-folded form names only that original and is not a
// directory of another kept path. Every other record is named by handle under
// HandleDirectory. Files are sorted by local name.
func mirrorLayout(records []resource.Object) []mirrorFile {
	records = slices.Clone(records)
	slices.SortFunc(records, func(a, b resource.Object) int { return strings.Compare(a.Str("handle"), b.Str("handle")) })
	groups := map[string][]resource.Object{}
	for _, record := range records {
		if name, ok := keptName(record.Str("path")); ok {
			groups[foldName(name)] = append(groups[foldName(name)], record)
		}
	}
	directories := map[string]bool{}
	for key := range groups {
		for i := strings.LastIndex(key, "/"); i > 0; i = strings.LastIndex(key[:i], "/") {
			directories[key[:i]] = true
		}
	}
	files, claimed := []mirrorFile{}, map[string]bool{}
	for _, record := range records {
		file := mirrorFile{Handle: record.Str("handle"), GrampsID: record.Str("gramps_id"), Checksum: record.Str("checksum")}
		name, ok := keptName(record.Str("path"))
		key := foldName(name)
		if ok && !directories[key] && sharesOriginal(groups[key]) {
			if claimed[key] {
				continue
			}
			file.Name = name
		} else {
			file.Name, file.ByHandle = handleName(record), true
			key = foldName(file.Name)
			switch {
			case record.Str("path") == "":
				file.Problem = "media record has no original path"
			case !safeHandle(file.Handle):
				file.Problem = "media handle cannot be used as a file name"
			case claimed[key]:
				file.Problem = "media handle differs from another only by case"
			}
		}
		claimed[key] = true
		files = append(files, file)
	}
	slices.SortFunc(files, func(a, b mirrorFile) int { return strings.Compare(a.Name, b.Name) })
	return files
}

// keptName returns the cleaned server path when it stays inside the mirror
// on this system, contains no drive or stream separator and lies outside
// HandleDirectory.
func keptName(original string) (string, bool) {
	name := path.Clean(strings.ReplaceAll(original, "\\", "/"))
	if original == "" || !utf8.ValidString(name) || strings.ContainsAny(name, ":\x00") || !filepath.IsLocal(filepath.FromSlash(name)) {
		return "", false
	}
	top, _, _ := strings.Cut(name, "/")
	return name, foldName(top) != foldName(HandleDirectory)
}

// sharesOriginal reports whether records naming one folded path all use the
// identical path and known checksum, so one local file serves them all.
func sharesOriginal(records []resource.Object) bool {
	checksum := records[0].Str("checksum")
	if len(records) > 1 && checksum == "" {
		return false
	}
	first, _ := keptName(records[0].Str("path"))
	for _, record := range records[1:] {
		if name, _ := keptName(record.Str("path")); name != first || record.Str("checksum") != checksum {
			return false
		}
	}
	return true
}

func handleName(record resource.Object) string {
	extension := path.Ext(strings.ReplaceAll(record.Str("path"), "\\", "/"))
	if len(extension) < 2 || len(extension) > 11 || strings.ContainsFunc(extension[1:], func(r rune) bool { return !isASCIIAlphanumeric(r) }) {
		extension = ""
	}
	return HandleDirectory + "/" + record.Str("handle") + extension
}

func safeHandle(handle string) bool {
	return handle != "" && !strings.ContainsFunc(handle, func(r rune) bool { return !isASCIIAlphanumeric(r) && r != '_' && r != '-' })
}

func isASCIIAlphanumeric(r rune) bool {
	return r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
}

var fold = cases.Fold()

// foldName compares names as case-insensitive or normalizing filesystems do.
func foldName(name string) string { return fold.String(norm.NFC.String(name)) }

// A filesystem may preserve a different case or Unicode spelling for the
// current original. A matching folded name alone can also be a stale copy.
func keptMirrorEntry(root *os.Root, entry fs.DirEntry, name, want string) (bool, error) {
	if want == "" || want == name {
		return want == name, nil
	}
	current, err := root.Lstat(filepath.FromSlash(want))
	if err != nil {
		return false, err
	}
	found, err := entry.Info()
	if err != nil {
		return false, err
	}
	return os.SameFile(current, found), nil
}

// pruneMirror removes files outside the mirror layout, then directories left empty.
func pruneMirror(ctx context.Context, root *os.Root, keep map[string]string) ([]string, error) {
	removed, directories := []string{}, []string{}
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if entry.IsDir() {
			directories = append(directories, name)
			return nil
		}
		if kept, err := keptMirrorEntry(root, entry, name, keep[foldName(name)]); err != nil || kept {
			return err
		}
		if err := atomicfile.RemoveInRoot(root, filepath.FromSlash(name)); err != nil {
			return err
		}
		removed = append(removed, name)
		return nil
	})
	if err != nil {
		return removed, err
	}
	for _, directory := range slices.Backward(directories) {
		entries, err := fs.ReadDir(root.FS(), directory)
		if err != nil {
			return removed, err
		}
		if len(entries) == 0 {
			if err := atomicfile.RemoveInRoot(root, filepath.FromSlash(directory)); err != nil {
				return removed, err
			}
		}
	}
	return removed, nil
}
