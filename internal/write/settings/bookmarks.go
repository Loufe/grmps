package settings

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
)

type BookmarkInput struct {
	Kind        resource.Type
	Ref, Action string
}
type BookmarkPlan struct {
	Server, Tree, Namespace, Handle, Action string
	Before, After, Record                   resource.Object
	Changed                                 bool
}

func prepareBookmark(ctx context.Context, client *gramps.Client, input BookmarkInput) (BookmarkPlan, error) {
	plan := BookmarkPlan{Namespace: input.Kind.Name, Action: input.Action}
	if _, err := endpoint.BookmarkKind(input.Kind.Name); err != nil {
		return plan, err
	}
	if input.Action != "add" && input.Action != "delete" {
		return plan, errors.New("invalid bookmark action")
	}
	var err error
	plan.Server, plan.Tree, err = endpoint.Binding(ctx, client)
	if err != nil {
		return plan, err
	}
	plan.Before, err = endpoint.BookmarkCatalog(ctx, client)
	if err != nil {
		return plan, err
	}
	handles, err := uniqueBookmarkHandles(plan.Before, input.Kind)
	if err != nil {
		return plan, err
	}
	plan.Handle, plan.Record, err = endpoint.BookmarkTarget(ctx, client, input.Kind, input.Ref, handles, input.Action == "delete")
	if err != nil {
		return plan, err
	}
	plan.After, err = resource.Clone(plan.Before)
	if err != nil {
		return plan, err
	}
	present := slices.Contains(handles, plan.Handle)
	plan.Changed = present != (input.Action == "add")
	if plan.Changed {
		if input.Action == "add" {
			handles = append(handles, plan.Handle)
		} else {
			handles = slices.DeleteFunc(handles, func(handle string) bool { return handle == plan.Handle })
		}
	}
	values := []any{}
	for _, handle := range handles {
		values = append(values, handle)
	}
	plan.After[plan.Namespace] = values
	return plan, nil
}

// bookmarkStorage names where native bookmarks live, unlike the web interface's browser bookmarks.
const bookmarkStorage = "native tree bookmarks"

// bookmarkPreview is a bookmark dry run: the record, the action and its namespace's list before and after.
type bookmarkPreview struct {
	write.PreviewHead
	Storage   string          `json:"storage"`
	Namespace string          `json:"namespace"`
	Handle    string          `json:"handle"`
	Action    string          `json:"action"`
	Changed   bool            `json:"changed"`
	Before    any             `json:"before"`
	After     any             `json:"after"`
	Record    resource.Object `json:"record"`
}

func (v bookmarkPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	kind, _ := resource.Find(v.Namespace)
	p.Line(v.Record.Str("gramps_id"), kind.Title(v.Record))
	p.Fields(output.Field("Bookmark action", v.Action), output.Field("Namespace", v.Namespace), output.Field("Changes planned", v.Changed))
	renderBookmarkCounts(p, v.Before, v.After)
	v.RenderText(p)
	return p.Err()
}

func renderBookmarkCounts(p *output.Layout, before, after any) {
	old, _ := before.([]any)
	current, _ := after.([]any)
	p.Fields(output.Field("Bookmarks before", len(old)), output.Field("Bookmarks after", len(current)))
}

func (plan BookmarkPlan) ReviewHash() (string, error) { return planmodel.Hash(plan) }
func (plan BookmarkPlan) Preview(hash string) output.Text {
	return bookmarkPreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, Storage: bookmarkStorage, Namespace: plan.Namespace, Handle: plan.Handle, Action: plan.Action, Changed: plan.Changed, Before: plan.Before[plan.Namespace], After: plan.After[plan.Namespace], Record: plan.Record}
}

// bookmarkValue is a bookmark write's record and its namespace's list before and after.
type bookmarkValue struct {
	Storage   string `json:"storage"`
	Namespace string `json:"namespace"`
	Handle    string `json:"handle"`
	GrampsID  string `json:"gramps_id"`
	Before    any    `json:"before"`
	Bookmarks any    `json:"bookmarks"`
}

func (r bookmarkValue) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Bookmarks", r.Namespace, r.GrampsID)
	renderBookmarkCounts(p, r.Before, r.Bookmarks)
	return p.Err()
}

func bookmarkWrite(input BookmarkInput) write.Reviewed[BookmarkPlan] {
	return write.Reviewed[BookmarkPlan]{
		Prepare: func(ctx context.Context, client *gramps.Client) (BookmarkPlan, error) {
			return prepareBookmark(ctx, client, input)
		},
		Stale:    "bookmark catalog, referenced record or tree changed since review; no write sent",
		Dispatch: applyBookmark,
	}
}

// applyBookmark sends the reviewed change and reads the catalog back, since
// bookmark writes return an empty 200 (server gap: responses without stored
// state).
func applyBookmark(ctx context.Context, session *write.Session, plan BookmarkPlan) (write.Result, error) {
	client := session.Client()
	// The list before the change keeps an unreviewed apply reversible from its output.
	value := bookmarkValue{Storage: bookmarkStorage, Namespace: plan.Namespace, Handle: plan.Handle, GrampsID: plan.Record.Str("gramps_id"), Before: plan.Before[plan.Namespace], Bookmarks: plan.After[plan.Namespace]}
	if !plan.Changed {
		return write.NoChange(value), nil
	}
	method, status, handle := "PUT", planmodel.Created, plan.Namespace+"/"+plan.Handle
	if plan.Action == "delete" {
		method, status = "DELETE", planmodel.Deleted
	}
	return applySettings(ctx, session, &settingsApply{
		Requests: []gramps.Request{{Method: method, Path: "bookmarks/" + plan.Namespace + "/" + url.PathEscape(plan.Handle)}},
		Read: func(ctx context.Context, _ *gramps.Response) (any, error) {
			return endpoint.BookmarkCatalog(ctx, client)
		},
		Want:     plan.After,
		Differs:  "native bookmark catalog differs from the reviewed change",
		Affected: []planmodel.Record{{Type: "bookmark", Handle: handle, Outcome: status}},
		Value:    value,
		Diff:     []planmodel.RecordDiff{{RecordRef: resource.RecordRef{Type: "bookmark", Handle: handle}, Changes: resource.Changes(plan.Before, plan.After)}},
		Recovery: "Inspect with " + output.Command("bookmarks list", nil, plan.Namespace) + " before retrying; the native record itself was not changed.",
		Details:  settingIntent{Namespace: plan.Namespace, Handle: plan.Handle, Intended: plan.After[plan.Namespace]},
	})
}

// BookmarkImportInput holds one tree's browser bookmark lists. Tree must be the
// session's bound tree; lists for another tree are never applied.
type BookmarkImportInput struct {
	Tree  string
	Lists map[string][]string
}

type bookmarkAddition struct{ Namespace, Handle string }

// BookmarkImportPlan appends browser-only bookmarks to the native lists in file
// order. Native entries keep their order; differences are reported, not applied.
type BookmarkImportPlan struct {
	Server, Tree  string
	Before, After resource.Object
	Namespaces    []BookmarkNamespace
	Additions     []bookmarkAddition
}

// BookmarkNamespace compares one namespace's browser and native bookmarks: the lists, what the import adds and what it leaves for inspection.
type BookmarkNamespace struct {
	Namespace     string            `json:"namespace"`
	Browser       []string          `json:"browser"`
	Before        []string          `json:"before"`
	After         []string          `json:"after"`
	Added         []resource.Object `json:"added"`
	Dangling      []string          `json:"dangling"`
	Duplicates    []string          `json:"duplicates"`
	NativeOnly    []string          `json:"native_only"`
	OrderConflict bool              `json:"order_conflict"`
}

func prepareBookmarkImport(ctx context.Context, client *gramps.Client, input BookmarkImportInput) (BookmarkImportPlan, error) {
	plan := BookmarkImportPlan{Namespaces: []BookmarkNamespace{}, Additions: []bookmarkAddition{}}
	var err error
	plan.Server, plan.Tree, err = endpoint.Binding(ctx, client)
	if err != nil {
		return plan, err
	}
	if input.Tree != plan.Tree {
		return plan, fault.InvalidInput(fmt.Errorf("browser bookmarks for tree %q cannot be imported into the session's tree %q", input.Tree, plan.Tree))
	}
	plan.Before, err = endpoint.BookmarkCatalog(ctx, client)
	if err != nil {
		return plan, err
	}
	plan.After, err = resource.Clone(plan.Before)
	if err != nil {
		return plan, err
	}
	for _, kind := range resource.Types {
		browser, ok := input.Lists[kind.Name]
		if !ok {
			continue
		}
		native, err := uniqueBookmarkHandles(plan.Before, kind)
		if err != nil {
			return plan, err
		}
		listed, duplicates := []string{}, []string{}
		for _, handle := range browser {
			if !slices.Contains(listed, handle) {
				listed = append(listed, handle)
			} else if !slices.Contains(duplicates, handle) {
				duplicates = append(duplicates, handle)
			}
		}
		isNative := func(handle string) bool { return slices.Contains(native, handle) }
		isListed := func(handle string) bool { return slices.Contains(listed, handle) }
		view, dangling, err := endpoint.BookmarkView(ctx, client, kind, slices.DeleteFunc(slices.Clone(listed), isNative))
		if err != nil {
			return plan, err
		}
		added, after := []resource.Object{}, slices.Clone(native)
		for _, entry := range view {
			if entry.Summary["dangling"] == true {
				continue
			}
			added = append(added, entry.Summary)
			after = append(after, entry.Summary.Str("handle"))
			plan.Additions = append(plan.Additions, bookmarkAddition{kind.Name, entry.Summary.Str("handle")})
		}
		values := []any{}
		for _, handle := range after {
			values = append(values, handle)
		}
		plan.After[kind.Name] = values
		shared := slices.DeleteFunc(slices.Clone(listed), func(handle string) bool { return !isNative(handle) })
		nativeShared := slices.DeleteFunc(slices.Clone(native), func(handle string) bool { return !isListed(handle) })
		plan.Namespaces = append(plan.Namespaces, BookmarkNamespace{
			Namespace: kind.Name, Browser: browser, Before: native, After: after, Added: added, Dangling: dangling, Duplicates: duplicates,
			NativeOnly: slices.DeleteFunc(slices.Clone(native), isListed), OrderConflict: !slices.Equal(shared, nativeShared),
		})
	}
	return plan, nil
}

// uniqueBookmarkHandles reads one namespace and refuses repeated native handles,
// which need inspection before the list is changed.
func uniqueBookmarkHandles(catalog resource.Object, kind resource.Type) ([]string, error) {
	handles, err := endpoint.BookmarkHandles(catalog, kind)
	if err != nil {
		return nil, err
	}
	for i, handle := range handles {
		if slices.Contains(handles[:i], handle) {
			return nil, errors.New("duplicate native bookmark handles require inspection before changing the list")
		}
	}
	return handles, nil
}

// bookmarkImportPreview is a browser bookmark import dry run: each namespace compared and how many bookmarks it adds.
type bookmarkImportPreview struct {
	write.PreviewHead
	Storage    string              `json:"storage"`
	Source     string              `json:"source"`
	Tree       string              `json:"tree"`
	Namespaces []BookmarkNamespace `json:"namespaces"`
	Additions  int                 `json:"additions"`
	Changed    bool                `json:"changed"`
}

func (v bookmarkImportPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Import bookmarks", v.Tree)
	p.Fields(output.Field("Source", v.Source), output.Field("Additions", v.Additions))
	renderBookmarkNamespaces(p, v.Namespaces)
	v.RenderText(p)
	return p.Err()
}

func renderBookmarkNamespaces(p *output.Layout, namespaces []BookmarkNamespace) {
	p.Section("Namespaces", len(namespaces), func(p *output.Layout) {
		var rows [][]string
		for _, ns := range namespaces {
			rows = append(rows, []string{ns.Namespace, strconv.Itoa(len(ns.Added)), strconv.Itoa(len(ns.Dangling)),
				strconv.Itoa(len(ns.Duplicates)), strconv.FormatBool(ns.OrderConflict)})
		}
		p.Table([]string{"Namespace", "Added", "Missing", "Duplicates", "Order conflict"}, rows)
	})
}

func (plan BookmarkImportPlan) ReviewHash() (string, error) { return planmodel.Hash(plan) }
func (plan BookmarkImportPlan) Preview(hash string) output.Text {
	return bookmarkImportPreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, Storage: bookmarkStorage, Source: "browser bookmark file", Tree: plan.Tree, Namespaces: plan.Namespaces, Additions: len(plan.Additions), Changed: len(plan.Additions) > 0}
}

// bookmarkImportValue is a browser bookmark import's tree and each namespace compared.
type bookmarkImportValue struct {
	Storage    string              `json:"storage"`
	Tree       string              `json:"tree"`
	Namespaces []BookmarkNamespace `json:"namespaces"`
}

func (r bookmarkImportValue) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Imported bookmarks", r.Tree)
	renderBookmarkNamespaces(p, r.Namespaces)
	return p.Err()
}

func bookmarkImportWrite(input BookmarkImportInput) write.Reviewed[BookmarkImportPlan] {
	return write.Reviewed[BookmarkImportPlan]{
		Prepare: func(ctx context.Context, client *gramps.Client) (BookmarkImportPlan, error) {
			return prepareBookmarkImport(ctx, client, input)
		},
		Stale:    "bookmark catalog, browser bookmark targets or tree changed since review; no write sent",
		Dispatch: applyBookmarkImport,
	}
}

func applyBookmarkImport(ctx context.Context, session *write.Session, plan BookmarkImportPlan) (write.Result, error) {
	client := session.Client()
	value := bookmarkImportValue{Storage: bookmarkStorage, Tree: plan.Tree, Namespaces: plan.Namespaces}
	if len(plan.Additions) == 0 {
		return write.NoChange(value), nil
	}
	apply := settingsApply{
		Read: func(ctx context.Context, _ *gramps.Response) (any, error) {
			return endpoint.BookmarkCatalog(ctx, client)
		},
		Want:     plan.After,
		Differs:  "native bookmark catalog differs from the reviewed import",
		Value:    value,
		Diff:     []planmodel.RecordDiff{{RecordRef: resource.RecordRef{Type: "bookmarks"}, Changes: resource.Changes(plan.Before, plan.After)}},
		Recovery: "Inspect bookmarks list, then preview bookmarks import again; bookmarks already present are skipped. Native records were not changed.",
		Details:  settingIntent{Tree: plan.Tree, Intended: plan.After},
	}
	for _, addition := range plan.Additions {
		apply.Requests = append(apply.Requests, gramps.Request{Method: "PUT", Path: "bookmarks/" + addition.Namespace + "/" + url.PathEscape(addition.Handle)})
		apply.Affected = append(apply.Affected, planmodel.Record{Type: "bookmark", Handle: addition.Namespace + "/" + addition.Handle, Outcome: planmodel.Created})
	}
	return applySettings(ctx, session, &apply)
}

type BookmarkOptions struct {
	Input  BookmarkInput
	DryRun bool
	Expect string
}

func Bookmark(ctx context.Context, runtime write.Runtime, options BookmarkOptions) (write.Result, error) {
	return bookmarkWrite(options.Input).Run(ctx, runtime, write.Review{Expect: options.Expect, DryRun: options.DryRun})
}

type BookmarkImportOptions struct {
	Input  BookmarkImportInput
	DryRun bool
	Expect string
}

func BookmarkImport(ctx context.Context, runtime write.Runtime, options BookmarkImportOptions) (write.Result, error) {
	return bookmarkImportWrite(options.Input).Run(ctx, runtime, write.Review{Expect: options.Expect, DryRun: options.DryRun, Required: true})
}
