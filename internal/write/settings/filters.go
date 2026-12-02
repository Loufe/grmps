package settings

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
)

type SavedFilterInput struct {
	Namespace, Name, Action string
	Patch                   resource.Object
	Cascade                 bool
}

// Validate checks what needs no server: a name the path routes can reach and a
// patch that does not rename the filter.
func (input SavedFilterInput) Validate() error {
	if err := resource.ValidateFilterName(input.Name); err != nil {
		return err
	}
	if name, supplied := input.Patch["name"]; supplied && name != input.Name {
		return fault.InvalidInput(errors.New("input name must match NAME; the native API does not rename filters"))
	}
	return nil
}

type SavedFilterPlan struct {
	Server, Tree            string
	Namespace, Name, Action string
	Before, After, Catalog  resource.Object
	Removed                 []RemovedFilter
	Blockers                []string
	Cascade, Changed        bool
}

// RemovedFilter is a saved filter a deletion removes, with its namespace.
type RemovedFilter struct {
	Namespace string          `json:"namespace"`
	Filter    resource.Object `json:"filter"`
}

func canonicalFilterCatalog(catalog resource.Object) (resource.Object, error) {
	copy, err := resource.Clone(catalog)
	if err != nil {
		return nil, err
	}
	for namespace := range copy {
		group := copy.Obj(namespace)
		for _, field := range []string{"filters", "rules"} {
			values, _, err := group.ObjectsField(field)
			if err != nil {
				return nil, err
			}
			key := "name"
			if field == "rules" {
				key = "rule"
			}
			slices.SortFunc(values, func(a, b resource.Object) int {
				if a.Str(key) < b.Str(key) {
					return -1
				}
				if a.Str(key) > b.Str(key) {
					return 1
				}
				return 0
			})
			group[field] = values
		}
	}
	return resource.Clone(copy)
}

func prepareSavedFilter(ctx context.Context, client *gramps.Client, input SavedFilterInput) (SavedFilterPlan, error) {
	plan := SavedFilterPlan{Namespace: input.Namespace, Name: input.Name, Action: input.Action, Cascade: input.Cascade, Removed: []RemovedFilter{}, Blockers: []string{}}
	if err := input.Validate(); err != nil {
		return plan, err
	}
	kind, ok := resource.Find(input.Namespace)
	if !ok || kind.Name != input.Namespace || kind == resource.Tags {
		return plan, errors.New("saved filters require a native record namespace other than tags")
	}
	if !slices.Contains([]string{"create", "edit", "delete"}, input.Action) {
		return plan, errors.New("invalid saved-filter action")
	}
	var err error
	plan.Server, plan.Tree, err = endpoint.Binding(ctx, client)
	if err != nil {
		return plan, err
	}
	catalog, err := resource.FilterCatalog(ctx, client)
	if err != nil {
		return plan, err
	}
	if catalog.Obj(input.Namespace) == nil {
		return plan, fmt.Errorf("server has no %s filter namespace", input.Namespace)
	}
	plan.Catalog, err = canonicalFilterCatalog(catalog)
	if err != nil {
		return plan, err
	}
	plan.Before = resource.FindSavedFilter(catalog, input.Namespace, input.Name)
	if input.Action == "delete" {
		if plan.Before == nil {
			return plan, nil
		}
		plan.Changed = true
		plan.Removed, plan.Blockers = savedFilterDeletion(catalog, input.Namespace, input.Name)
		if len(plan.Removed) > 1 && !input.Cascade {
			plan.Blockers = append(plan.Blockers, "dependent filters require --cascade and the reviewed --expect hash")
		}
		return plan, nil
	}
	if input.Action == "edit" && plan.Before == nil {
		return plan, fmt.Errorf("saved filter %s/%s does not exist", input.Namespace, input.Name)
	}
	base := plan.Before
	if base == nil {
		base = resource.Object{"name": input.Name}
	}
	after, err := resource.Clone(base)
	if err != nil {
		return plan, err
	}
	for key, value := range input.Patch {
		after[key] = value
	}
	plan.After, err = resource.NormalizeSavedFilter(catalog, input.Namespace, after)
	if err != nil {
		return plan, err
	}
	if err := resource.ValidateSavedFilterCycles(catalog, input.Namespace, plan.After); err != nil {
		return plan, err
	}
	plan.Changed = !reflect.DeepEqual(plan.Before, plan.After)
	if input.Action == "create" && plan.Before != nil && plan.Changed {
		return plan, fmt.Errorf("saved filter %s/%s already exists with a different definition; use edit", input.Namespace, input.Name)
	}
	if plan.Changed {
		// Native read-only evaluation owns Python regex, date and GOQL grammar.
		inline := resource.Object{"rules": plan.After["rules"], "function": plan.After["function"], "invert": plan.After["invert"]}
		body, err := resource.Encode(inline)
		if err != nil {
			return plan, err
		}
		if _, err := client.Get(ctx, input.Namespace+"/", url.Values{"rules": {string(body)}, "pagesize": {"1"}, "keys": {"handle"}}); err != nil {
			return plan, fmt.Errorf("native rule validation failed before any write: %w", err)
		}
	}
	return plan, nil
}

// Native force-delete considers any same-namespace rule value a dependency.
// Mirror that behavior, detect its recursive cycles, and block cross-namespace
// dependencies that the native cascade cannot safely delete.
func savedFilterDeletion(catalog resource.Object, namespace, name string) ([]RemovedFilter, []string) {
	removed, blockers := []RemovedFilter{}, []string{}
	seen, visiting := map[string]bool{}, map[string]bool{}
	var walk func(string)
	walk = func(target string) {
		if visiting[target] {
			blockers = append(blockers, "native cascading deletion encounters a dependency cycle through "+target)
			return
		}
		if seen[target] {
			return
		}
		visiting[target], seen[target] = true, true
		removed = append(removed, RemovedFilter{Namespace: namespace, Filter: resource.FindSavedFilter(catalog, namespace, target)})
		for _, filter := range resource.List(catalog.Obj(namespace)["filters"]) {
			if filter.Str("name") == target {
				continue
			}
			dependent := false
			for _, rule := range resource.List(filter["rules"]) {
				values, _, _ := rule.ArrayField("values")
				if slices.Contains(values, any(target)) {
					dependent = true
				}
			}
			if dependent {
				walk(filter.Str("name"))
			}
		}
		delete(visiting, target)
	}
	walk(name)
	for _, ns := range slices.Sorted(maps.Keys(catalog)) {
		if ns == namespace {
			continue
		}
		for _, filter := range resource.List(catalog.Obj(ns)["filters"]) {
			for _, edge := range resource.SavedFilterReferences(catalog, ns, filter) {
				if edge.Namespace == namespace && seen[edge.Name] {
					blockers = append(blockers, fmt.Sprintf("%s/%s references %s/%s; edit or delete it first", ns, filter.Str("name"), namespace, edge.Name))
				}
			}
		}
	}
	slices.SortFunc(removed, func(a, b RemovedFilter) int {
		return strings.Compare(a.Filter.Str("name"), b.Filter.Str("name"))
	})
	return removed, blockers
}

func (plan SavedFilterPlan) ReviewHash() (string, error) { return planmodel.Hash(plan) }

// savedFilterPreview is a saved filter dry run: the filter before and after, the filters a deletion removes and what blocks the change.
type savedFilterPreview struct {
	write.PreviewHead
	Namespace string          `json:"namespace"`
	Name      string          `json:"name"`
	Action    string          `json:"action"`
	Changed   bool            `json:"changed"`
	Before    resource.Object `json:"before"`
	After     resource.Object `json:"after"`
	Removed   []RemovedFilter `json:"removed"`
	Blockers  []string        `json:"blockers"`
	CanApply  bool            `json:"can_apply"`
}

func (v savedFilterPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Saved filter:", v.Namespace, v.Name)
	p.Fields(output.Field("Action", v.Action), output.Field("Can apply", v.CanApply), output.Field("Changes planned", v.Changed))
	p.Document(planmodel.RecordDiff{Changes: resource.Changes(v.Before, v.After)})
	renderRemovedFilters(p, v.Removed)
	if len(v.Blockers) > 0 {
		p.Section("Blockers", len(v.Blockers), func(p *output.Layout) {
			for _, blocker := range v.Blockers {
				p.Line(blocker)
			}
		})
	}
	v.RenderText(p)
	return p.Err()
}

func (plan SavedFilterPlan) Preview(hash string) output.Text {
	return savedFilterPreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, Namespace: plan.Namespace, Name: plan.Name, Action: plan.Action, Changed: plan.Changed, Before: plan.Before, After: plan.After, Removed: plan.Removed, Blockers: plan.Blockers, CanApply: len(plan.Blockers) == 0}
}

// savedFilterValue is a saved filter write's filter as stored, null once deleted, and the filters a deletion removed.
type savedFilterValue struct {
	Namespace string          `json:"namespace"`
	Name      string          `json:"name"`
	Filter    resource.Object `json:"filter"`
	Removed   []RemovedFilter `json:"removed,omitempty"`
}

func (r savedFilterValue) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Saved filter:", r.Namespace, r.Name)
	p.Fields(output.Field("Description", r.Filter.Str("comment")), output.Field("Rule operator", r.Filter.Str("function")))
	renderRemovedFilters(p, r.Removed)
	return p.Err()
}

func renderRemovedFilters(p *output.Layout, removed []RemovedFilter) {
	if len(removed) == 0 {
		return
	}
	p.Section("Removed filters", len(removed), func(p *output.Layout) {
		for _, item := range removed {
			p.Line(item.Namespace, item.Filter.Str("name"))
		}
	})
}

// savedFilterIntent adds the filters a deletion meant to remove to what a saved filter write meant to store.
type savedFilterIntent struct {
	settingIntent
	Removed []RemovedFilter `json:"removed"`
}

func (r savedFilterIntent) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Document(r.settingIntent)
	renderRemovedFilters(p, r.Removed)
	return p.Err()
}

func savedFilterWrite(input SavedFilterInput) write.Reviewed[SavedFilterPlan] {
	return write.Reviewed[SavedFilterPlan]{
		Prepare: func(ctx context.Context, client *gramps.Client) (SavedFilterPlan, error) {
			return prepareSavedFilter(ctx, client, input)
		},
		Stale:    "saved filters or tree binding changed since review; no write sent",
		Dispatch: applySavedFilter,
	}
}

// applySavedFilter verifies the whole expected catalog, since saved-filter
// writes return only a message (server gap: responses without stored state).
func applySavedFilter(ctx context.Context, session *write.Session, plan SavedFilterPlan) (write.Result, error) {
	client := session.Client()
	if len(plan.Blockers) > 0 {
		return write.Result{}, fmt.Errorf("filter change blocked: %v", plan.Blockers)
	}
	value := &savedFilterValue{Namespace: plan.Namespace, Name: plan.Name, Filter: plan.After}
	if !plan.Changed {
		return write.NoChange(value), nil
	}
	status := map[string]planmodel.Status{"create": planmodel.Created, "edit": planmodel.Updated, "delete": planmodel.Deleted}[plan.Action]
	receipts := []planmodel.Record{{Type: "filter", Handle: plan.Namespace + "/" + plan.Name, Outcome: status}}
	// A filter has no handle; its namespace and name identify it.
	diff := planmodel.RecordDiff{RecordRef: resource.RecordRef{Type: "filter", Handle: plan.Namespace + "/" + plan.Name}, Changes: resource.Changes(plan.Before, plan.After)}
	request := gramps.Request{Method: "POST", Path: "filters/" + plan.Namespace}
	if plan.Action == "edit" {
		request.Method = "PUT"
	}
	want, err := plan.expectedCatalog()
	if err != nil {
		return write.Result{}, err
	}
	if plan.Action == "delete" {
		request.Method, request.Path = "DELETE", request.Path+"/"+url.PathEscape(plan.Name)
		if plan.Cascade {
			request.Query = url.Values{"force": {""}}
		}
		receipts = []planmodel.Record{}
		for _, removed := range plan.Removed {
			receipts = append(receipts, planmodel.Record{Type: "filter", Handle: plan.Namespace + "/" + removed.Filter.Str("name"), Outcome: status})
		}
		value.Removed = plan.Removed
	} else {
		request.Body, err = resource.Encode(plan.After)
		if err != nil {
			return write.Result{}, err
		}
	}
	return applySettings(ctx, session, &settingsApply{
		Requests: []gramps.Request{request},
		Explain:  savedFilterUnavailable,
		Read: func(ctx context.Context, _ *gramps.Response) (any, error) {
			stored, err := resource.FilterCatalog(ctx, client)
			if err != nil {
				return nil, fmt.Errorf("filter write was sent but catalog readback failed: %w", err)
			}
			if plan.After != nil {
				value.Filter = resource.FindSavedFilter(stored, plan.Namespace, plan.Name)
			}
			return canonicalFilterCatalog(stored)
		},
		Want:     want,
		Differs:  "native filter catalog does not match the intended change; inspect before retrying",
		Affected: receipts,
		Value:    value,
		Diff:     []planmodel.RecordDiff{diff},
		Recovery: "Inspect with " + output.Command("filters list", nil, plan.Namespace) + " and " + output.Command("filters get", nil, plan.Namespace, plan.Name) + " before retrying",
		Details:  savedFilterIntent{settingIntent: settingIntent{Namespace: plan.Namespace, Name: plan.Name, Intended: plan.After}, Removed: plan.Removed},
	})
}

// expectedCatalog is the reviewed catalog with the plan's filter replaced, or
// removed along with the dependents a deletion cascades to.
func (plan SavedFilterPlan) expectedCatalog() (resource.Object, error) {
	want, err := resource.Clone(plan.Catalog)
	if err != nil {
		return nil, err
	}
	names, filters := []string{plan.Name}, []resource.Object{}
	for _, removed := range plan.Removed {
		names = append(names, removed.Filter.Str("name"))
	}
	for _, filter := range resource.List(want.Obj(plan.Namespace)["filters"]) {
		if !slices.Contains(names, filter.Str("name")) {
			filters = append(filters, filter)
		}
	}
	if plan.After != nil {
		filters = append(filters, plan.After)
	}
	want.Obj(plan.Namespace)["filters"] = filters
	return canonicalFilterCatalog(want)
}

func savedFilterUnavailable(err error) error {
	var api *gramps.APIError
	if errors.As(err, &api) && api.StatusCode == 405 {
		return fmt.Errorf("native saved-filter changes are unavailable (multi-tree deployments disable them, or this server lacks the endpoint): %w", err)
	}
	return err
}

type SavedFilterOptions struct {
	Input  SavedFilterInput
	Expect string
	DryRun bool
}

func SavedFilter(ctx context.Context, runtime write.Runtime, options SavedFilterOptions) (write.Result, error) {
	return savedFilterWrite(options.Input).Run(ctx, runtime, write.Review{Expect: options.Expect, DryRun: options.DryRun, Required: true})
}
