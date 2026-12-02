package endpoint

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func BookmarkKind(value string) (resource.Type, error) {
	kind, ok := resource.Find(value)
	if !ok || kind == resource.Tags {
		return resource.Type{}, errors.New("bookmarks require a native record type other than tags")
	}
	return kind, nil
}

func BookmarkCatalog(ctx context.Context, client *gramps.Client) (resource.Object, error) {
	return resource.ReadJSON[resource.Object](ctx, client, "bookmarks/", nil, "invalid native bookmark catalog")
}

func BookmarkHandles(catalog resource.Object, kind resource.Type) ([]string, error) {
	handles, present, err := catalog.HandlesField(kind.Name)
	if err != nil {
		return nil, fmt.Errorf("native bookmarks: %w", err)
	}
	if !present {
		return nil, fmt.Errorf("server does not expose native %s bookmarks", kind.Name)
	}
	for _, handle := range handles {
		if !resource.PathSegment(handle, "\x00") {
			return nil, errors.New("native bookmark list contains an invalid handle")
		}
	}
	return handles, nil
}

// BookmarkTarget permits deleting a dangling bookmark by its listed or explicit
// handle. Add and ordinary ID lookup still require an existing native record.
func BookmarkTarget(ctx context.Context, client *gramps.Client, kind resource.Type, ref string, handles []string, allowMissing bool) (string, resource.Object, error) {
	handle, direct := resource.HandleReference(ref)
	if !strings.HasPrefix(ref, "id:") && slices.Contains(handles, ref) {
		handle, direct = ref, true
	}
	if direct {
		if !resource.PathSegment(handle, "\x00") {
			return "", nil, errors.New("invalid bookmark handle")
		}
		record, err := resource.Stored(ctx, client, kind, handle)
		if allowMissing && resource.IsNotFound(err) {
			return handle, nil, nil
		}
		return handle, record, err
	}
	record, err := resource.NewLookup(client).Find(ctx, kind, ref)
	if err != nil {
		return "", nil, err
	}
	return record.Str("handle"), record, nil
}

// BookmarkEntry is a bookmarked record's summary, marked dangling when the
// record no longer exists.
type BookmarkEntry struct {
	Summary resource.Object `json:",embed"`
	title   string
}

// BookmarkView resolves ordered bookmark handles to record summaries. A handle
// whose record no longer exists stays in place as a dangling entry.
func BookmarkView(ctx context.Context, client *gramps.Client, kind resource.Type, handles []string) ([]BookmarkEntry, []string, error) {
	query := url.Values{"keys": {kind.Summary().Keys}}
	if kind.Summary().Profile {
		query.Set("profile", "self")
	}
	records, err := resource.StoredBatch(ctx, client, kind, handles, nil, query)
	if err != nil {
		return nil, nil, err
	}
	view, dangling := []BookmarkEntry{}, []string{}
	for _, handle := range handles {
		record := records[handle]
		if record == nil {
			view = append(view, BookmarkEntry{Summary: resource.Object{"handle": handle, "dangling": true}})
			if !slices.Contains(dangling, handle) {
				dangling = append(dangling, handle)
			}
			continue
		}
		entry := kind.Summary().Of(record)
		entry["dangling"] = false
		view = append(view, BookmarkEntry{Summary: entry, title: kind.Title(record)})
	}
	return view, dangling, nil
}

// BrowserBookmarks selects one tree's ordered lists from the web UI's
// localStorage "bookmarks" value, which maps tree IDs to namespace lists.
func BrowserBookmarks(data []byte, tree string) (map[string][]string, error) {
	var file resource.Object
	if err := jsoninput.Decode(data, &file); err != nil || file == nil {
		return nil, fault.InvalidInput(errors.New("browser bookmark file must be a JSON object keyed by tree ID"))
	}
	value, ok := file[tree]
	if !ok {
		return nil, fault.InvalidInput(fmt.Errorf("browser bookmark file has no entry for tree %q (trees: %s)", tree, strings.Join(slices.Sorted(maps.Keys(file)), ", ")))
	}
	namespaces, ok := value.(map[string]any)
	if !ok {
		return nil, fault.InvalidInput(fmt.Errorf("browser bookmarks for tree %q must be an object of namespace lists", tree))
	}
	lists := map[string][]string{}
	for namespace, value := range namespaces {
		kind, err := BookmarkKind(namespace)
		if err != nil || kind.Name != namespace {
			return nil, fault.InvalidInput(fmt.Errorf("browser bookmark namespace %q is not a native bookmark collection", namespace))
		}
		lists[namespace], err = BookmarkHandles(resource.Object{namespace: value}, kind)
		if err != nil {
			return nil, fault.InvalidInput(fmt.Errorf("browser bookmarks %s: %w", namespace, err))
		}
	}
	return lists, nil
}

// BookmarkLists returns every known native namespace's ordered handles.
func BookmarkLists(catalog resource.Object) (map[string][]string, error) {
	lists := map[string][]string{}
	for _, kind := range resource.Types {
		if _, present := catalog[kind.Name]; !present || kind == resource.Tags {
			continue
		}
		handles, err := BookmarkHandles(catalog, kind)
		if err != nil {
			return nil, err
		}
		lists[kind.Name] = handles
	}
	return lists, nil
}

// BookmarkState reports whether a record is in its namespace's tree
// bookmarks, and the record while it exists.
type BookmarkState struct {
	Storage      string          `json:"storage"`
	Namespace    string          `json:"namespace"`
	Handle       string          `json:"handle"`
	Bookmarked   bool            `json:"bookmarked"`
	RecordExists bool            `json:"record_exists"`
	Record       resource.Object `json:"record"`
}

func GetBookmark(ctx context.Context, client *gramps.Client, kind resource.Type, ref string) (BookmarkState, error) {
	catalog, err := BookmarkCatalog(ctx, client)
	if err != nil {
		return BookmarkState{}, err
	}
	handles, err := BookmarkHandles(catalog, kind)
	if err != nil {
		return BookmarkState{}, err
	}
	handle, record, err := BookmarkTarget(ctx, client, kind, ref, handles, true)
	if err != nil {
		return BookmarkState{}, err
	}
	return BookmarkState{Storage: bookmarkStorage, Namespace: kind.Name, Handle: handle, Bookmarked: slices.Contains(handles, handle), RecordExists: record != nil, Record: record}, nil
}

const bookmarkStorage = "native tree bookmarks"

// BookmarkNamespace is one namespace's bookmarks in order, as record summaries
// or dangling handles, and the handles whose records no longer exist.
type BookmarkNamespace struct {
	Namespace string          `json:"namespace"`
	Bookmarks []BookmarkEntry `json:"bookmarks"`
	Count     int             `json:"count"`
	Dangling  []string        `json:"dangling"`
}

// BookmarkListing is the tree bookmarks of one namespace, or of every
// namespace with the catalog entries grmps cannot resolve.
type BookmarkListing struct {
	Storage string `json:"storage"`
	*BookmarkNamespace
	Namespaces []BookmarkNamespace `json:"namespaces,omitzero"`
	Unresolved resource.Object     `json:"unresolved,omitzero"`
	Complete   bool                `json:"complete"`
}

func ListBookmarks(ctx context.Context, client *gramps.Client, kind resource.Type) (BookmarkListing, error) {
	catalog, err := BookmarkCatalog(ctx, client)
	if err != nil {
		return BookmarkListing{}, err
	}
	if kind.Name != "" {
		handles, err := BookmarkHandles(catalog, kind)
		if err != nil {
			return BookmarkListing{}, err
		}
		view, err := bookmarkNamespace(ctx, client, kind, handles)
		if err != nil {
			return BookmarkListing{}, err
		}
		return BookmarkListing{Storage: bookmarkStorage, BookmarkNamespace: &view, Complete: true}, nil
	}
	lists, err := BookmarkLists(catalog)
	if err != nil {
		return BookmarkListing{}, err
	}
	namespaces, unresolved := []BookmarkNamespace{}, resource.Object{}
	for _, kind := range resource.Types {
		if handles, ok := lists[kind.Name]; ok {
			view, err := bookmarkNamespace(ctx, client, kind, handles)
			if err != nil {
				return BookmarkListing{}, err
			}
			namespaces = append(namespaces, view)
		}
	}
	for name, value := range catalog {
		if _, ok := lists[name]; !ok {
			unresolved[name] = value
		}
	}
	return BookmarkListing{Storage: bookmarkStorage, Namespaces: namespaces, Unresolved: unresolved, Complete: true}, nil
}

func bookmarkNamespace(ctx context.Context, client *gramps.Client, kind resource.Type, handles []string) (BookmarkNamespace, error) {
	view, dangling, err := BookmarkView(ctx, client, kind, handles)
	if err != nil {
		return BookmarkNamespace{}, err
	}
	return BookmarkNamespace{Namespace: kind.Name, Bookmarks: view, Count: len(view), Dangling: dangling}, nil
}

// BrowserBookmarkReport describes a browser bookmark file for one tree: how
// many bookmarks each namespace holds, the handles whose records are missing,
// and the file the command saved.
type BrowserBookmarkReport struct {
	Storage  string              `json:"storage"`
	Tree     string              `json:"tree"`
	Counts   map[string]int      `json:"counts"`
	Dangling map[string][]string `json:"dangling"`
	File     string              `json:"file"`
}

func BrowserBookmarkExport(ctx context.Context, client *gramps.Client, requestedTree string) (resource.Object, BrowserBookmarkReport, error) {
	_, tree, err := Binding(ctx, client)
	if err != nil {
		return nil, BrowserBookmarkReport{}, err
	}
	if requestedTree != tree {
		return nil, BrowserBookmarkReport{}, fault.InvalidInput(fmt.Errorf("--tree %q does not match the session's tree %q", requestedTree, tree))
	}
	catalog, err := BookmarkCatalog(ctx, client)
	if err != nil {
		return nil, BrowserBookmarkReport{}, err
	}
	lists, err := BookmarkLists(catalog)
	if err != nil {
		return nil, BrowserBookmarkReport{}, err
	}
	report := BrowserBookmarkReport{Storage: "browser bookmark file", Tree: tree, Counts: map[string]int{}, Dangling: map[string][]string{}}
	for _, kind := range resource.Types {
		handles, ok := lists[kind.Name]
		if !ok {
			continue
		}
		_, missing, err := BookmarkView(ctx, client, kind, handles)
		if err != nil {
			return nil, BrowserBookmarkReport{}, err
		}
		report.Counts[kind.Name] = len(handles)
		if len(missing) > 0 {
			report.Dangling[kind.Name] = missing
		}
	}
	// The web UI stores every tree's lists under one localStorage key.
	return resource.Object{tree: lists}, report, nil
}
