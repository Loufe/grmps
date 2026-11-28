package importplan

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

type SupportingCandidate struct {
	Handle   string          `json:"handle"`
	GrampsID string          `json:"gramps_id"`
	Reasons  []string        `json:"reasons"`
	Incoming resource.Object `json:"incoming"`
	Context  resource.Object `json:"context"`
	Record   resource.Object `json:"record"`
}

func supportingKind(kind planmodel.Kind) bool {
	return slices.Contains([]planmodel.Kind{"source", "place", "event"}, kind)
}

// sourceContext retains dates, location hierarchy, ownership and reference
// metadata from the incoming collection. A matching label is only a suggestion.
func sourceContext(snapshot *collection.Snapshot, record collection.Record, bySource map[string]Match) resource.Object {
	owners := []resource.Object{}
	seen := map[string]bool{record.Ref: true}
	var visit func(string, int, []string)
	visit = func(ref string, depth int, via []string) {
		for _, link := range snapshot.Incoming(ref) {
			if seen[link.From] {
				continue
			}
			seen[link.From] = true
			owner, err := snapshot.Get(link.From)
			if err != nil {
				continue
			}
			match := bySource[owner.Ref]
			owners = append(owners, resource.Object{"source": owner.Ref, "kind": owner.Kind, "label": owner.Label, "date": owner.Date, "fields": owner.Fields, "reference": link, "action": match.Action, "handle": match.Ref, "via": via})
			if depth > 0 && (owner.Kind == "citation" || owner.Kind == "event" || owner.Kind == "name") {
				visit(owner.Ref, depth-1, append(append([]string{}, via...), owner.Ref))
			}
		}
	}
	visit(record.Ref, 2, []string{})
	locations := []resource.Object{}
	for _, link := range snapshot.Outgoing(record.Ref) {
		if !slices.Contains([]string{"place", "site", "parent_place", "repository", "source"}, link.Kind) {
			continue
		}
		target, err := snapshot.Get(link.To)
		if err != nil {
			continue
		}
		locations = append(locations, resource.Object{"source": target.Ref, "kind": target.Kind, "label": target.Label, "date": target.Date, "fields": target.Fields, "reference": link, "handle": bySource[target.Ref].Ref})
	}
	return resource.Object{"source": record.Ref, "kind": record.Kind, "label": record.Label, "date": record.Date, "fields": record.Fields, "raw": comparisonRow(record.Raw), "locations": locations, "owners": owners}
}

// supportingSelection holds one kind's label matches before candidate reads.
type supportingSelection struct {
	kind     resource.Type
	handles  []string
	selected map[string]map[string][]string // native handle -> source -> reasons
	incoming map[string]resource.Object
}

// findSupportingCandidates scans each compact discovery projection once, then
// reads every candidate record, its contextual owners and its locations in
// bounded batches. Equal labels never approve identity reuse, and generic event
// types alone do not create suggestions. Existing owners come from the mapping's
// current snapshots, read earlier in the same workflow.
func findSupportingCandidates(ctx context.Context, client *gramps.Client, snapshot *collection.Snapshot, matches []Match) (map[string][]SupportingCandidate, error) {
	bySource := map[string]Match{}
	for _, match := range matches {
		bySource[match.Source] = match
	}
	selections := []supportingSelection{}
	targets := []resource.Reference{}
	for _, kind := range []planmodel.Kind{"source", "place", "event"} {
		selection, err := selectSupporting(ctx, client, snapshot, matches, bySource, kind)
		if err != nil {
			return nil, err
		}
		if len(selection.handles) == 0 {
			continue
		}
		selections = append(selections, selection)
		for _, handle := range selection.handles {
			targets = append(targets, resource.Reference{Type: selection.kind, Handle: handle})
		}
	}
	result := map[string][]SupportingCandidate{}
	if len(targets) == 0 {
		return result, nil
	}
	lookup := resource.NewLookup(client)
	owners, err := lookup.RecordOwnersBatch(ctx, targets, 2)
	if err != nil {
		return nil, fmt.Errorf("read supporting candidates: %w", err)
	}
	natives, locations, err := readSupportingRecords(ctx, lookup, targets)
	if err != nil {
		return nil, err
	}
	for _, selection := range selections {
		for _, handle := range selection.handles {
			key := selection.kind.Name + "/" + handle
			native := natives[key]
			candidateContext := resource.Object{"owners": owners[key], "date": native["date"], "locations": locations[key]}
			for ref, reasons := range selection.selected[handle] {
				result[ref] = append(result[ref], SupportingCandidate{Handle: handle, GrampsID: native.Str("gramps_id"), Reasons: reasons, Incoming: selection.incoming[ref], Context: candidateContext, Record: native})
			}
		}
	}
	return result, nil
}

// readSupportingRecords reads each candidate and the places it references,
// keyed by type name and handle, batching all place reads.
func readSupportingRecords(ctx context.Context, lookup *resource.Lookup, targets []resource.Reference) (map[string]resource.Object, map[string][]resource.Object, error) {
	places := resource.Places
	natives := map[string]resource.Object{}
	locationHandles := map[string][]string{}
	allLocations := []string{}
	for _, target := range targets {
		key := target.Type.Name + "/" + target.Handle
		native, err := lookup.ByHandle(ctx, target.Type, target.Handle)
		if err != nil {
			return nil, nil, err
		}
		natives[key] = native
		if native.Str("place") != "" {
			locationHandles[key] = append(locationHandles[key], native.Str("place"))
		}
		for _, ref := range resource.List(native["placeref_list"]) {
			locationHandles[key] = append(locationHandles[key], ref.Str("ref"))
		}
		allLocations = append(allLocations, locationHandles[key]...)
	}
	if err := lookup.Batch(ctx, places, allLocations); err != nil {
		return nil, nil, err
	}
	locations := map[string][]resource.Object{}
	for _, target := range targets {
		key := target.Type.Name + "/" + target.Handle
		locations[key] = []resource.Object{}
		for _, location := range locationHandles[key] {
			place, err := lookup.ByHandle(ctx, places, location)
			if err != nil {
				return nil, nil, err
			}
			locations[key] = append(locations[key], place)
		}
	}
	return natives, locations, nil
}

// selectSupporting matches one kind's created records against its compact
// native catalog, read only when that kind has creations to review.
func selectSupporting(ctx context.Context, client *gramps.Client, snapshot *collection.Snapshot, matches []Match, bySource map[string]Match, kind planmodel.Kind) (supportingSelection, error) {
	typeInfo := kind.Type()
	selection := supportingSelection{kind: typeInfo, selected: map[string]map[string][]string{}, incoming: map[string]resource.Object{}}
	requests := []collection.Record{}
	for _, match := range matches {
		if match.Kind == kind && match.Action == ActionCreate {
			record, err := snapshot.Get(match.Source)
			if err != nil {
				return selection, err
			}
			requests = append(requests, *record)
		}
	}
	if len(requests) == 0 {
		return selection, nil
	}
	catalog, err := readSupportingCatalog(ctx, client, kind)
	if err != nil {
		return selection, err
	}
	for _, record := range requests {
		selection.incoming[record.Ref] = sourceContext(snapshot, record, bySource)
		request, err := newSupportingRequest(snapshot, bySource, kind, record, catalog)
		if err != nil {
			return selection, err
		}
		for _, native := range request.natives {
			reasons, ok := request.reasons(snapshot, native, catalog)
			if !ok {
				continue
			}
			handle := native.Str("handle")
			if selection.selected[handle] == nil {
				selection.selected[handle] = map[string][]string{}
			}
			selection.selected[handle][record.Ref] = reasons
		}
	}
	for handle := range selection.selected {
		selection.handles = append(selection.handles, handle)
	}
	slices.Sort(selection.handles)
	return selection, nil
}

// supportingCatalog indexes a kind's compact native records by normalized
// label, with places also indexed by handle for hierarchy checks. Events are
// also indexed by handle and by their type with each piece of evidence, so a
// created event visits only the natives that can give it a reason.
type supportingCatalog struct {
	byKey      map[string][]resource.Object
	places     map[string]resource.Object
	events     map[string]catalogEvent
	byEvidence map[catalogEvidence][]resource.Object
}

// catalogEvent holds a native event's type key and comparable evidence,
// computed once per catalog.
type catalogEvent struct {
	native                 resource.Object
	key, dateText, details string
}

type catalogEvidence struct {
	key, field, value string
}

func readSupportingCatalog(ctx context.Context, client *gramps.Client, kind planmodel.Kind) (supportingCatalog, error) {
	keys := map[string]string{"source": "handle,title,author,pubinfo", "place": "handle,title,name,alt_names,placeref_list", "event": "handle,type,date,description,place"}[string(kind)]
	page, err := resource.ReadCollection(ctx, client, kind.Type().Name+"/", url.Values{"pagesize": {"500"}, "keys": {keys}})
	if err != nil {
		return supportingCatalog{}, err
	}
	catalog := supportingCatalog{byKey: map[string][]resource.Object{}, places: map[string]resource.Object{}, events: map[string]catalogEvent{}, byEvidence: map[catalogEvidence][]resource.Object{}}
	for _, native := range page.Records {
		if key := normalized(native.Str("type")); kind == "event" && key != "" {
			event := catalogEvent{native: native, key: key, dateText: dates.DateText(native.Obj("date")), details: normalized(native.Str("description"))}
			catalog.events[native.Str("handle")] = event
			for _, evidence := range []catalogEvidence{{key, "date", event.dateText}, {key, "description", event.details}} {
				if evidence.value != "" {
					catalog.byEvidence[evidence] = append(catalog.byEvidence[evidence], native)
				}
			}
		}
		labels := []string{native.Str("title")}
		if kind == "event" {
			labels = []string{native.Str("type")}
		}
		if kind == "place" {
			labels = nativePlaceNames(native)
			catalog.places[native.Str("handle")] = native
		}
		for _, label := range labels {
			key := normalized(label)
			if key != "" {
				catalog.byKey[key] = append(catalog.byKey[key], native)
			}
		}
	}
	return catalog, nil
}

// supportingRequest is a created record with its label candidates and the
// evidence that can confirm them.
type supportingRequest struct {
	kind              planmodel.Kind
	record            collection.Record
	natives           []resource.Object
	ownerEvents       map[string]bool
	dateText, details string
}

func newSupportingRequest(snapshot *collection.Snapshot, bySource map[string]Match, kind planmodel.Kind, record collection.Record, catalog supportingCatalog) (supportingRequest, error) {
	request := supportingRequest{kind: kind, record: record, natives: catalog.byKey[normalized(record.Label)], ownerEvents: map[string]bool{}}
	if kind == "place" {
		request.natives = catalog.byKey[normalized(incomingPlaceName(record))]
	}
	if kind != "event" {
		return request, nil
	}
	for _, link := range snapshot.Incoming(record.Ref) {
		match := bySource[link.From]
		if match.Action != ActionExisting || (match.Kind != "person" && match.Kind != "family") {
			continue
		}
		if match.Snapshot == nil {
			return request, fmt.Errorf("existing %s has no current snapshot; repeat matching", match.Source)
		}
		for _, ref := range resource.List(match.Snapshot["event_ref_list"]) {
			request.ownerEvents[ref.Str("ref")] = true
		}
	}
	if len(request.natives) > 0 {
		d, _, err := convertDate(record.Date)
		if err != nil {
			return request, err
		}
		request.dateText, request.details = dates.DateText(d), normalized(record.Event.Description)
	}
	request.natives = request.eventCandidates(catalog)
	return request, nil
}

// eventCandidates returns the natives of the created event's type that its
// owners reference or whose date or description agree; no other can give a reason.
func (r supportingRequest) eventCandidates(catalog supportingCatalog) []resource.Object {
	key := normalized(r.record.Label)
	candidates := []resource.Object{}
	seen := map[string]bool{}
	add := func(natives ...resource.Object) {
		for _, native := range natives {
			if handle := native.Str("handle"); !seen[handle] {
				seen[handle] = true
				candidates = append(candidates, native)
			}
		}
	}
	for _, handle := range slices.Sorted(maps.Keys(r.ownerEvents)) {
		if event, ok := catalog.events[handle]; ok && event.key == key {
			add(event.native)
		}
	}
	for _, evidence := range []catalogEvidence{{key, "date", r.dateText}, {key, "description", r.details}} {
		if evidence.value != "" {
			add(catalog.byEvidence[evidence]...)
		}
	}
	return candidates
}

// reasons explains why a label candidate may be the created record, or
// reports that the kind's evidence rules it out.
func (r supportingRequest) reasons(snapshot *collection.Snapshot, native resource.Object, catalog supportingCatalog) ([]string, bool) {
	reasons := []string{"label agrees; identity requires review"}
	switch r.kind {
	case "place":
		if !placeHierarchyAgrees(snapshot, r.record.Ref, native.Str("handle"), catalog.places) {
			return nil, false
		}
		for _, link := range snapshot.Outgoing(r.record.Ref) {
			if link.Kind == "parent_place" {
				return append(reasons, "enclosing place names agree"), true
			}
		}
	case "source":
		author := fieldValues(r.record, "author", "creator")
		if author != "" && native.Str("author") != "" {
			if normalized(author) != normalized(native.Str("author")) {
				return nil, false
			}
			reasons = append(reasons, "author agrees")
		}
	case "event":
		evidence := []string{}
		event := catalog.events[native.Str("handle")]
		if r.ownerEvents[native.Str("handle")] {
			evidence = append(evidence, "resolved owner references this event")
		}
		if r.dateText != "" && r.dateText == event.dateText {
			evidence = append(evidence, "recorded date agrees")
		}
		if r.details != "" && r.details == event.details {
			evidence = append(evidence, "description agrees")
		}
		if len(evidence) == 0 {
			return nil, false
		}
		reasons = append(reasons, evidence...)
	}
	return reasons, true
}

func reviewSupportingCreation(mapping Mapping, candidates map[string][]SupportingCandidate) error {
	unreviewed := []string{}
	reviewedAppends := map[string]bool{}
	if mapping.Comparison != nil {
		for _, change := range mapping.Comparison.Changes {
			if change.ReviewRequired && change.Effect == "append" {
				reviewedAppends[change.Source] = true
			}
		}
	}
	for _, record := range mapping.Records {
		if record.SupportingChoice != "" && (!supportingKind(record.Kind) || record.Action != ActionCreate || record.SupportingChoice != "create") {
			return fmt.Errorf("supporting_choice on %s is only valid as create on a source, place or event creation", record.Source)
		}
		if supportingKind(record.Kind) && record.Action == ActionCreate && len(candidates[record.Source]) > 0 && record.SupportingChoice != "create" && !reviewedAppends[record.Source] {
			unreviewed = append(unreviewed, record.Source)
		}
	}
	if len(unreviewed) > 0 {
		return fmt.Errorf("possible supporting-record duplicates for %s; inspect supporting_candidates, choose action existing with ref, or explicitly set action create and supporting_choice create", strings.Join(unreviewed, ", "))
	}
	return nil
}
