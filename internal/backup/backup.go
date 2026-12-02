// Package backup saves tree exports, media archives and media mirrors to local
// files. It only reads from Gramps and never takes the write lock.
package backup

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

type TreeOptions struct {
	Directory string
	NoMedia   bool
	MaxWait   time.Duration
	now       func() time.Time
}

// TreeBackup reports a backup: the saved tree export, its size and the media records it lists, the media archive once saved, whether the backup is complete and whether the tree changed meanwhile.
type TreeBackup struct {
	Tree         string `json:"tree"`
	TreeBytes    int64  `json:"tree_bytes"`
	MediaRecords int    `json:"media_records"`
	*MediaBackup
	Complete         bool              `json:"complete"`
	TransactionCheck *TransactionCheck `json:"transaction_check"`
}

// MediaBackup is a backup's saved media archive: its file, size and file count and how the originals the tree export references match it.
type MediaBackup struct {
	Media      string     `json:"media"`
	MediaBytes int64      `json:"media_bytes"`
	MediaFiles int        `json:"media_files"`
	MediaAudit mediaAudit `json:"media_audit"`
}

// Tree downloads a checked native tree export and, unless NoMedia, its media
// archive into Directory without overwriting earlier backups.
func Tree(ctx context.Context, client *gramps.Client, options TreeOptions) (*TreeBackup, error) {
	if err := job.ValidateMaxWait(options.MaxWait); err != nil {
		return nil, err
	}
	if err := atomicfile.MkdirAll(options.Directory, 0700); err != nil {
		return nil, fmt.Errorf("create backup directory: %w", err)
	}
	check, err := startTransactionCheck(ctx, client, options.MaxWait)
	if err != nil {
		return nil, err
	}
	if options.now == nil {
		options.now = time.Now
	}
	stamp := options.now().UTC().Format("20060102T150405.000Z")
	observe.Emit(ctx, observe.Event{Kind: "progress", Message: "Backup: download tree export"})
	var treeSize int64
	var export backupTree
	treePath, err := atomicfile.CreateUnique(options.Directory, backupName("tree-", stamp, ".gramps"), func(w io.Writer) error {
		var err error
		if treeSize, err = download(ctx, client, "exporters/gramps/file", w, options.MaxWait); err != nil {
			return fmt.Errorf("export tree: %w", err)
		}
		return nil
	}, func(partial string) error {
		if err := checkBackupSize(partial, treeSize); err != nil {
			return err
		}
		var err error
		export, err = inspectTreeExport(ctx, partial)
		return err
	})
	if err != nil {
		return nil, err
	}
	result := &TreeBackup{Tree: treePath, TreeBytes: treeSize, MediaRecords: len(export.media), TransactionCheck: &check.report}
	if err := check.recheck(ctx, &check.report.AfterExport); err != nil {
		return result, fmt.Errorf("tree saved to %s, but transaction verification failed: %w", treePath, err)
	}
	observe.Emit(ctx, observe.Event{Kind: "progress", Message: "Backup: tree export verified"})
	if !options.NoMedia {
		observe.Emit(ctx, observe.Event{Kind: "progress", Message: "Backup: prepare media archive"})
		ready, err := prepareMediaArchive(ctx, client, options.MaxWait)
		if err != nil {
			return result, fmt.Errorf("tree saved to %s, but the media archive failed: %w", treePath, err)
		}
		// Pair the archive with the tree's published name when it is free.
		treeStamp := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(treePath), "tree-"), ".gramps")
		observe.Emit(ctx, observe.Event{Kind: "progress", Message: "Backup: download media archive"})
		var mediaSize int64
		var files int
		var names map[string]int
		mediaPath, err := atomicfile.CreateUnique(options.Directory, backupName("media-", treeStamp, ".zip"), func(w io.Writer) error {
			var err error
			if mediaSize, err = downloadJobResult(ctx, client, ready, w, options.MaxWait); err != nil {
				return fmt.Errorf("the media download failed: %w", err)
			}
			return nil
		}, func(partial string) error {
			var err error
			if err = checkBackupSize(partial, mediaSize); err == nil {
				files, names, err = inspectMediaArchive(ctx, partial)
			}
			if err != nil {
				return fmt.Errorf("the media archive is invalid and was not saved: %w", err)
			}
			return nil
		})
		if err != nil {
			return result, fmt.Errorf("tree saved to %s, but %w", treePath, err)
		}
		result.MediaBackup = &MediaBackup{Media: mediaPath, MediaBytes: mediaSize, MediaFiles: files, MediaAudit: auditBackupMedia(export, names)}
		observe.Emit(ctx, observe.Event{Kind: "progress", Message: "Backup: media archive verified"})
		if err := check.recheck(ctx, &check.report.AfterMedia); err != nil {
			return result, fmt.Errorf("backup saved, but transaction verification failed: %w", err)
		}
	}
	var failures []error
	if check.changed {
		failures = append(failures, fault.Conflict(errors.New("tree changed during backup; valid artifacts were retained; repeat backup for a consistent capture")))
	}
	if result.MediaBackup != nil && result.MediaAudit.MissingCount > 0 {
		failures = append(failures, fmt.Errorf("media backup is missing %d originals referenced by the saved tree; inspect media_audit.missing", result.MediaAudit.MissingCount))
	}
	result.Complete = len(failures) == 0
	return result, errors.Join(failures...)
}

// transactionCheck compares the newest transaction after each saved artifact
// with the one before the export. Without history access it stays unchecked.
type transactionCheck struct {
	client             *gramps.Client
	limit              time.Duration
	before             string
	available, changed bool
	report             TransactionCheck
}

// TransactionCheck reports whether the tree changed during a backup, which is never an atomic snapshot: the newest transaction before the export and after each saved file, and whether they all match. Unchanged is null until a check proves it; without history access, reason says why.
type TransactionCheck struct {
	AtomicSnapshot bool   `json:"atomic_snapshot"`
	BeforeExport   string `json:"before_export"`
	AfterExport    string `json:"after_export,omitempty"`
	AfterMedia     string `json:"after_media,omitempty"`
	Unchanged      *bool  `json:"unchanged"`
	Reason         string `json:"reason,omitempty"`
}

func startTransactionCheck(ctx context.Context, client *gramps.Client, limit time.Duration) (*transactionCheck, error) {
	before, available, err := latestTransaction(ctx, client, limit)
	if err != nil {
		return nil, err
	}
	check := &transactionCheck{client: client, limit: limit, before: before, available: available, report: TransactionCheck{BeforeExport: before}}
	if !available {
		check.report.Reason = "transaction history is unavailable to this account or server"
	}
	return check, nil
}

// recheck records the newest transaction in after and whether every
// transaction so far matches the one before the export.
func (c *transactionCheck) recheck(ctx context.Context, after *string) error {
	if !c.available {
		return nil
	}
	id, ok, err := latestTransaction(ctx, c.client, c.limit)
	if err == nil && !ok {
		err = errors.New("transaction history became unavailable during the backup")
	}
	if err != nil {
		return err
	}
	c.changed = c.changed || id != c.before
	unchanged := !c.changed
	*after, c.report.Unchanged = id, &unchanged
	return nil
}

// latestTransaction returns the newest transaction ID, "0" for an empty
// history, and ok=false when this account or server has no history access.
func latestTransaction(ctx context.Context, client *gramps.Client, limit time.Duration) (string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	id, err := resource.TransactionBoundary(ctx, client)
	var apiErr *gramps.APIError
	if errors.As(err, &apiErr) && (apiErr.StatusCode == 403 || apiErr.StatusCode == 404 || apiErr.StatusCode == 405) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("check backup transaction boundary: %w", err)
	}
	return id, true, nil
}

// backupName numbers a name that collides with an earlier backup taken in the
// same millisecond.
func backupName(prefix, stamp, extension string) func(int) string {
	return func(attempt int) string {
		if attempt == 0 {
			return prefix + stamp + extension
		}
		return fmt.Sprintf("%s%s-%d%s", prefix, stamp, attempt+1, extension)
	}
}

// checkBackupSize confirms the flushed partial file holds every received byte.
func checkBackupSize(file string, size int64) error {
	info, err := os.Stat(file)
	if err != nil {
		return err
	}
	if info.Size() != size {
		return fmt.Errorf("saved %d bytes but received %d", info.Size(), size)
	}
	return nil
}

// download streams an API response into w and returns its size.
func download(ctx context.Context, client *gramps.Client, path string, w io.Writer, limit time.Duration) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	resp, err := client.Do(ctx, gramps.Request{Method: "GET", Path: path, Into: w})
	if err != nil {
		return 0, err
	}
	return resp.Size, nil
}

type backupMediaRecord struct {
	Handle   string `json:"handle"`
	GrampsID string `json:"gramps_id"`
	Path     string `json:"path,omitempty"`
}

type backupTree struct {
	mediaPath string
	media     []backupMediaRecord
}

// treeHeader is the Gramps XML header; exports write mediapath inside it.
type treeHeader struct {
	Created []struct {
		Date    string `xml:"date,attr"`
		Version string `xml:"version,attr"`
	} `xml:"created"`
	MediaPath []string `xml:"mediapath"`
}

type treeObject struct {
	Handle string `xml:"handle,attr"`
	ID     string `xml:"id,attr"`
	Files  []struct {
		Src string `xml:"src,attr"`
	} `xml:"file"`
}

// namespaceTokens rejects every element outside the root's namespace,
// including those inside decoded and skipped subtrees.
type namespaceTokens struct {
	decoder   *xml.Decoder
	namespace string
}

func (r *namespaceTokens) Token() (xml.Token, error) {
	token, err := r.decoder.Token()
	if start, ok := token.(xml.StartElement); ok && err == nil {
		if r.namespace == "" {
			r.namespace = start.Name.Space
		}
		if start.Name.Space != r.namespace {
			return nil, errors.New("tree export contains an element outside the Gramps XML namespace")
		}
	}
	return token, err
}

// inspectTreeExport verifies the entire document and gzip checksum, collecting
// original paths from the saved snapshot rather than the changing live tree.
func inspectTreeExport(ctx context.Context, file string) (tree backupTree, resultErr error) {
	f, err := fileinput.Open(ctx, file)
	if err != nil {
		return tree, err
	}
	defer func() { _ = f.Close() }()
	input, err := fileinput.Decompress(fileinput.ContextReader(ctx, f))
	if err != nil {
		return tree, fmt.Errorf("invalid gzip tree export: %w", err)
	}
	scan := treeExportScan{decoder: xml.NewTokenDecoder(&namespaceTokens{decoder: xml.NewDecoder(input)}), tree: &tree}
	for {
		token, err := scan.decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return tree, invalidTreeExport(err)
		}
		if err := scan.token(token); err != nil {
			return tree, err
		}
	}
	if !scan.root || !scan.closed || !scan.header {
		return tree, errors.New("tree export is missing the Gramps database root or required header")
	}
	return tree, nil
}

func invalidTreeExport(err error) error { return fmt.Errorf("invalid Gramps tree export: %w", err) }

// treeExportScan checks a tree export's single database root and header
// while collecting its media objects.
type treeExportScan struct {
	decoder              *xml.Decoder
	tree                 *backupTree
	root, header, closed bool
}

func (s *treeExportScan) token(token xml.Token) error {
	switch element := token.(type) {
	case xml.StartElement:
		return s.start(element)
	case xml.EndElement:
		s.closed = true
	case xml.CharData:
		if (!s.root || s.closed) && strings.TrimSpace(string(element)) != "" {
			return errors.New("tree export contains text outside the database root")
		}
	}
	return nil
}

func (s *treeExportScan) start(element xml.StartElement) error {
	if !s.root {
		if element.Name.Local != "database" || !strings.HasPrefix(element.Name.Space, "http://gramps-project.org/xml/") {
			return errors.New("tree export must contain one Gramps database root with its XML namespace")
		}
		s.root = true
		return nil
	}
	if s.closed {
		return errors.New("tree export must contain one Gramps database root with its XML namespace")
	}
	switch element.Name.Local {
	case "header":
		return s.decodeHeader(element)
	case "objects":
		return decodeTreeObjects(s.decoder, s.tree)
	}
	if err := s.decoder.Skip(); err != nil {
		return invalidTreeExport(err)
	}
	return nil
}

func (s *treeExportScan) decodeHeader(element xml.StartElement) error {
	if s.header {
		return errors.New("tree export contains more than one header")
	}
	s.header = true
	var value treeHeader
	if err := s.decoder.DecodeElement(&value, &element); err != nil {
		return invalidTreeExport(err)
	}
	if len(value.Created) != 1 || value.Created[0].Date == "" || value.Created[0].Version == "" {
		return errors.New("tree export needs one header.created with a date and version")
	}
	if len(value.MediaPath) > 1 {
		return errors.New("tree export contains more than one header.mediapath")
	}
	if len(value.MediaPath) == 1 {
		s.tree.mediaPath = value.MediaPath[0]
	}
	return nil
}

// decodeTreeObjects collects media objects until the objects element closes.
func decodeTreeObjects(decoder *xml.Decoder, tree *backupTree) error {
	for {
		token, err := decoder.Token()
		if err != nil {
			return invalidTreeExport(err)
		}
		switch element := token.(type) {
		case xml.EndElement:
			return nil
		case xml.StartElement:
			if element.Name.Local != "object" {
				if err := decoder.Skip(); err != nil {
					return invalidTreeExport(err)
				}
				continue
			}
			var object treeObject
			if err := decoder.DecodeElement(&object, &element); err != nil {
				return invalidTreeExport(err)
			}
			if len(object.Files) > 1 {
				return fmt.Errorf("media %s has more than one file", object.ID)
			}
			// Gramps XML prefixes handles with an underscore.
			record := backupMediaRecord{Handle: strings.TrimPrefix(object.Handle, "_"), GrampsID: object.ID}
			if len(object.Files) == 1 {
				record.Path = object.Files[0].Src
			}
			tree.media = append(tree.media, record)
		}
	}
}

// openZip opens a regular-file ZIP archive through fileinput.
func openZip(ctx context.Context, file string) (*os.File, *zip.Reader, error) {
	f, err := fileinput.Open(ctx, file)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		return nil, nil, errors.Join(err, f.Close())
	}
	reader, err := zip.NewReader(f, info.Size())
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("open archive %s: %w", file, err), f.Close())
	}
	return f, reader, nil
}

// inspectMediaArchive reads every regular entry to check data and CRCs. Duplicate
// names are permitted: the S3 exporter writes one entry per media reference.
func inspectMediaArchive(ctx context.Context, filePath string) (int, map[string]int, error) {
	f, archive, err := openZip(ctx, filePath)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = f.Close() }()
	files := 0
	names := make(map[string]int)
	for _, file := range archive.File {
		if file.FileInfo().IsDir() {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			return 0, nil, fmt.Errorf("open media entry %s: %w", file.Name, err)
		}
		_, readErr := io.Copy(io.Discard, fileinput.ContextReader(ctx, reader))
		if err := errors.Join(readErr, reader.Close()); err != nil {
			return 0, nil, fmt.Errorf("read media entry %s: %w", file.Name, err)
		}
		files++
		names[backupPath(file.Name)]++
	}
	return files, names, nil
}

func backupPath(value string) string { return path.Clean(strings.ReplaceAll(value, "\\", "/")) }

// mediaReferences lists the media records naming one original path.
type mediaReferences struct {
	Path    string              `json:"path"`
	Records []backupMediaRecord `json:"records"`
}

type mediaAudit struct {
	Complete           bool                `json:"complete"`
	UniquePaths        int                 `json:"unique_paths"`
	MatchedPaths       int                 `json:"matched_paths"`
	MissingCount       int                 `json:"missing_count"`
	Missing            []mediaReferences   `json:"missing"`
	EmptyPaths         []backupMediaRecord `json:"empty_paths"`
	SharedPaths        []mediaReferences   `json:"shared_paths"`
	SharedReferences   int                 `json:"shared_references"`
	ArchiveUniquePaths int                 `json:"archive_unique_paths"`
	UnreferencedPaths  []string            `json:"unreferenced_paths"`
}

func auditBackupMedia(tree backupTree, names map[string]int) mediaAudit {
	audit := mediaAudit{Missing: []mediaReferences{}, EmptyPaths: []backupMediaRecord{}, SharedPaths: []mediaReferences{}, UnreferencedPaths: []string{}, ArchiveUniquePaths: len(names)}
	paths := make(map[string][]backupMediaRecord)
	for _, record := range tree.media {
		if record.Path == "" {
			audit.EmptyPaths = append(audit.EmptyPaths, record)
			continue
		}
		name := tree.relativeName(record.Path)
		paths[name] = append(paths[name], record)
	}
	audit.UniquePaths = len(paths)
	for _, name := range slices.Sorted(maps.Keys(paths)) {
		records := paths[name]
		if names[name] == 0 {
			audit.Missing = append(audit.Missing, mediaReferences{name, records})
		} else {
			audit.MatchedPaths++
		}
		if len(records) > 1 {
			audit.SharedPaths = append(audit.SharedPaths, mediaReferences{name, records})
			audit.SharedReferences += len(records) - 1
		}
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if _, ok := paths[name]; !ok {
			audit.UnreferencedPaths = append(audit.UnreferencedPaths, name)
		}
	}
	audit.MissingCount = len(audit.Missing) + len(audit.EmptyPaths)
	audit.Complete = audit.MissingCount == 0
	return audit
}

// prepareMediaArchive dispatches exactly once and waits for the native result
// within one overall limit.
func prepareMediaArchive(ctx context.Context, client *gramps.Client, limit time.Duration) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	operation, err := job.NativeOperation(ctx, client, client.Do, "media/archive/", nil, job.NativeOptions{Wait: true, MaxWait: limit, PollInterval: 2 * time.Second}, false)
	if err != nil {
		return nil, err
	}
	ready, err := job.ResultObject(operation.Result)
	if name, _ := ready["file_name"].(string); err == nil && name == "" {
		err = errors.New("the server did not report the media archive's file name")
	}
	if err != nil && operation.JobID != "" {
		err = fmt.Errorf("%w; inspect with %s", err, output.Command("server-job get", nil, operation.JobID))
	}
	if err != nil {
		return nil, err
	}
	return ready, nil
}

// downloadJobResult streams a finished job's artifact into w and returns its size.
func downloadJobResult(ctx context.Context, client *gramps.Client, ready any, w io.Writer, limit time.Duration) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	download, err := (job.Runtime{Client: client}).DownloadResult(ctx, ready, w)
	if err != nil {
		return 0, err
	}
	return download.Bytes, nil
}

// relativeName strips the tree's absolute base media path from an exported
// original path; other paths keep their exported form.
func (tree backupTree) relativeName(original string) string {
	name := backupPath(original)
	base := strings.TrimSuffix(backupPath(tree.mediaPath), "/") + "/"
	absolute := path.IsAbs(name) || len(name) > 2 && name[1] == ':' && name[2] == '/'
	if absolute && tree.mediaPath != "" && strings.HasPrefix(name, base) {
		return strings.TrimPrefix(name, base)
	}
	return name
}
