package write

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
)

// DNAProvenance selects the citation of a DNA result: Citation reuses an
// explicitly selected citation; Source creates one with Page.
type DNAProvenance struct {
	Citation, Source, Page string
}

func (p DNAProvenance) selected() bool { return p.Citation != "" || p.Source != "" }

func (p DNAProvenance) validate() error {
	if p.Citation != "" && p.Source != "" {
		return errors.New("choose --citation or --source")
	}
	if p.Page != "" && p.Source == "" {
		return errors.New("--page applies to a citation created with --source")
	}
	return nil
}

// DNAResult adds input validation and the native Y-DNA view to a mutation.
type DNAResult struct {
	MutationResult
	Validation output.Text
	Native     resource.Object
	// NativeError reports a failed read of an analysis the write only
	// reports; the stored write stays verified.
	NativeError string
}

type DNAMatchOptions struct {
	Action           string // add, edit or remove
	Person, Match    string
	AssociationIndex int // -1 selects the only DNA association to Match
	Segments         *string
	Note             string // An explicitly selected existing note
	Provenance       DNAProvenance
	Private          *bool
	Expect           string
	DryRun           bool
}

// Validate checks flags and the segment table structure before any request.
func (o DNAMatchOptions) Validate() error {
	return fault.InvalidInput(o.validate())
}

func (o DNAMatchOptions) validate() error {
	switch o.Action {
	case "add":
		if (o.Segments == nil) == (o.Note == "") {
			return errors.New("supply --segments or select an existing --note")
		}
		if o.AssociationIndex >= 0 {
			return errors.New("--association-index selects an existing association; use edit-match")
		}
		if !o.Provenance.selected() {
			return errors.New("select --citation or --source to cite the match")
		}
	case "edit":
		if (o.Segments == nil) != (o.Note == "") {
			return errors.New("--segments replaces the text of an explicitly selected --note")
		}
		if o.Segments == nil && !o.Provenance.selected() && o.Private == nil {
			return errors.New("supply --note with --segments, --citation/--source or --private")
		}
	case "remove":
		if o.Segments != nil || o.Note != "" || o.Private != nil || o.Provenance != (DNAProvenance{}) {
			return errors.New("remove-match selects an association only")
		}
	default:
		return fmt.Errorf("unknown DNA match action %q", o.Action)
	}
	if err := o.Provenance.validate(); err != nil {
		return err
	}
	if o.Segments != nil {
		if err := endpoint.CheckDNAStructure(*o.Segments).Err(); err != nil {
			return err
		}
	}
	return planmodel.ValidateReviewHash(o.Expect)
}

// DNAMatchReport describes the changed association: the native parse of its
// segment table and every note native match analysis reads for it, so
// segments a shared citation contributes are visible before the write.
type DNAMatchReport struct {
	AssociationIndex int                   `json:"association_index"` // -1 after removal.
	Segments         *endpoint.DNAAnalysis `json:"segments,omitempty"`
	Notes            []DNAMatchNote        `json:"notes"`
}

func (r DNAMatchReport) WriteText(w io.Writer) error {
	p := output.NewText(w)
	if r.AssociationIndex >= 0 {
		p.Fields(output.Field("DNA association index", r.AssociationIndex))
	}
	if r.Segments != nil {
		p.Document(*r.Segments)
	}
	if len(r.Notes) > 0 {
		p.Section("Notes read for segments", len(r.Notes), func(p *output.Layout) {
			for _, note := range r.Notes {
				p.Linef("%s: %d segments", note.GrampsID, note.Segments)
			}
		})
	}
	return p.Err()
}

// DNAMatchNote is a note native match analysis reads, directly or through
// a citation, with the number of segments it parses from it.
type DNAMatchNote struct {
	Handle   string `json:"handle"`
	GrampsID string `json:"gramps_id"`
	Citation string `json:"citation,omitempty"` // Gramps ID of the citation holding the note.
	Segments int    `json:"segments"`
}

type dnaMatchPlan struct {
	Mutation MutationPlan
	Hash     string
	Index    int // Association index after the write; -1 after removal.
	Segments *endpoint.DNAAnalysis
	Notes    []DNAMatchNote
}

// DNAMatch adds, edits or removes one directional DNA association from Person
// to Match. Segment text is stored verbatim in an association note and the
// association cites a citation. The native parse is reported, not verified.
func (runtime Runtime) DNAMatch(ctx context.Context, o DNAMatchOptions) (DNAResult, error) {
	if o.Segments != nil {
		// Headerless side detection reads each row's sixth value unstripped
		// (gramps-web-api 3.26.1 api/dna.py:146-150), so a CRLF row's "M\r"
		// would hide the side column; store LF line endings.
		text := strings.ReplaceAll(*o.Segments, "\r\n", "\n")
		o.Segments = &text
	}
	if err := o.Validate(); err != nil {
		return DNAResult{}, err
	}
	plan := dnaMatchPlan{Index: -1, Notes: []DNAMatchNote{}}
	result, err := runtime.ApplyReviewedMutation(ctx, Review{Expect: o.Expect, DryRun: o.DryRun}, "person, DNA evidence or tree changed since review; no write sent", func(ctx context.Context, client *gramps.Client) (MutationPlan, string, error) {
		var err error
		plan, err = prepareDNAMatch(ctx, client, o)
		return plan.Mutation, plan.Hash, err
	})
	notes := slices.Clone(plan.Notes)
	if result.Preview != nil {
		names := createdNames(plan.Mutation.Steps)
		for i, note := range notes {
			if name, found := names[note.Handle]; found {
				notes[i].Handle = name
			}
		}
	}
	return DNAResult{MutationResult: result, Validation: DNAMatchReport{AssociationIndex: plan.Index, Segments: plan.Segments, Notes: notes}}, err
}

func prepareDNAMatch(ctx context.Context, client *gramps.Client, o DNAMatchOptions) (dnaMatchPlan, error) {
	lookup := resource.NewLookup(client)
	people := resource.People
	plan := dnaMatchPlan{Index: -1, Notes: []DNAMatchNote{}}
	match, err := lookup.Find(ctx, people, o.Match)
	if err != nil {
		return plan, err
	}
	evidence := dnaEvidence{lookup: lookup, client: client, planned: map[string]resource.Object{}}
	mutation, err := PlanPrepared(ctx, lookup, MutationInput{Kind: people, Ref: o.Person}, func(ctx context.Context, lookup *resource.Lookup, person resource.Object) (resource.Object, error) {
		if person.Str("handle") == match.Str("handle") {
			return nil, fault.InvalidInput(errors.New("a person cannot be their own DNA match"))
		}
		refs, _, err := person.ObjectsField("person_ref_list")
		if err != nil {
			return nil, err
		}
		existing := []int{}
		for i, ref := range refs {
			if ref.Str("rel") == endpoint.DNARelation && ref.Str("ref") == match.Str("handle") {
				existing = append(existing, i)
			}
		}
		list, _ := person["person_ref_list"].([]any)
		var association resource.Object
		if o.Action == "add" {
			if len(existing) > 0 {
				return nil, fault.Ambiguous(fmt.Errorf("%s already has a DNA association to %s at index %v; select it with edit-match", o.Person, o.Match, existing))
			}
			association = resource.Object{"_class": "PersonRef", "ref": match.Str("handle"), "rel": endpoint.DNARelation, "private": o.Private != nil && *o.Private, "citation_list": []any{}, "note_list": []any{}}
			plan.Index = len(list)
			person["person_ref_list"] = append(list, map[string]any(association))
		} else {
			index, err := selectIndex(o.AssociationIndex, existing, "DNA association from "+o.Person+" to "+o.Match, "--association-index")
			if err != nil {
				return nil, err
			}
			if o.Action == "remove" {
				person["person_ref_list"] = slices.Delete(slices.Clone(list), index, index+1)
			} else {
				association, plan.Index = refs[index], index
				if o.Private != nil {
					association["private"] = *o.Private
				}
			}
		}
		if association == nil {
			return person, nil
		}
		return person, evidence.match(ctx, o, association, &plan)
	})
	if err != nil {
		return plan, err
	}
	plan.Mutation = evidence.precede(mutation)
	plan.Hash, err = MutationReviewHash(ctx, client, plan.Mutation)
	return plan, err
}

func selectIndex(selected int, candidates []int, what, flag string) (int, error) {
	switch {
	case selected >= 0 && !slices.Contains(candidates, selected):
		return 0, fault.InvalidInput(fmt.Errorf("%s %d does not select a %s; candidates: %v", flag, selected, what, candidates))
	case selected >= 0:
		return selected, nil
	case len(candidates) == 0:
		return 0, fault.InvalidInput(fmt.Errorf("no %s exists", what))
	case len(candidates) > 1:
		return 0, fault.Ambiguous(fmt.Errorf("%s is ambiguous (indexes %v); select one with %s", what, candidates, flag))
	}
	return candidates[0], nil
}

// dnaEvidence plans the notes and citations a DNA result cites, before the
// person write that references them.
type dnaEvidence struct {
	lookup  *resource.Lookup
	client  *gramps.Client
	steps   []Step
	planned map[string]resource.Object // Created or updated citations and notes by handle.
}

func (e *dnaEvidence) add(step Step) {
	e.steps = append(e.steps, step)
	e.planned[step.After.Str("handle")] = step.After
}

// precede places planned evidence before the person write that cites it.
func (e *dnaEvidence) precede(plan MutationPlan) MutationPlan {
	plan.Steps = slices.Concat(e.steps, plan.Steps)
	if plan.RecordStep >= 0 {
		plan.RecordStep += len(e.steps)
	}
	return plan
}

func (e *dnaEvidence) record(ctx context.Context, kind resource.Type, handle string) (resource.Object, error) {
	if record := e.planned[handle]; record != nil {
		return record, nil
	}
	return e.lookup.ByHandle(ctx, kind, handle)
}

func (e *dnaEvidence) match(ctx context.Context, o DNAMatchOptions, association resource.Object, plan *dnaMatchPlan) error {
	private := o.Private != nil && *o.Private
	target := ""
	if o.Segments != nil || o.Note != "" {
		note, analysis, err := e.matchSegments(ctx, o, association, private)
		if err != nil {
			return err
		}
		target, plan.Segments = note, &analysis
	}
	if o.Provenance.selected() {
		handle, err := e.citation(ctx, o.Provenance, private)
		if err != nil {
			return err
		}
		if err := resource.EditHandleList(association, "citation_list", []string{handle}, nil); err != nil {
			return err
		}
	}
	if target != "" && len(handleList(association, "citation_list")) == 0 {
		return fault.InvalidInput(errors.New("the DNA association cites no citation; select --citation or --source"))
	}
	var err error
	plan.Notes, err = e.notes(ctx, association, target, plan.Segments)
	return err
}

// matchSegments prepares one segment note and reports its native parse,
// refusing a table the parser reads no segments from.
func (e *dnaEvidence) matchSegments(ctx context.Context, o DNAMatchOptions, association resource.Object, private bool) (string, endpoint.DNAAnalysis, error) {
	target, text, err := e.matchNote(ctx, o, association, private)
	if err != nil {
		return "", endpoint.DNAAnalysis{}, err
	}
	if o.Action == "add" {
		if err := resource.EditHandleList(association, "note_list", []string{target}, nil); err != nil {
			return "", endpoint.DNAAnalysis{}, err
		}
	}
	analysis, err := e.analyze(ctx, text)
	if err != nil {
		return "", analysis, err
	}
	if analysis.Segments == 0 {
		return "", analysis, fault.InvalidInput(errors.New("the native parser reads no DNA segments from the table"))
	}
	return target, analysis, nil
}

// analyze checks the table structure before parsing it natively, since the
// parser fails on the rows the structure check refuses.
func (e *dnaEvidence) analyze(ctx context.Context, text string) (endpoint.DNAAnalysis, error) {
	structure := endpoint.CheckDNAStructure(text)
	if err := structure.Err(); err != nil {
		return endpoint.DNAAnalysis{}, err
	}
	native, err := endpoint.DNAParse(ctx, e.client, text)
	if err != nil {
		return endpoint.DNAAnalysis{}, err
	}
	return endpoint.AnalyzeDNA(structure, native), nil
}

func (e *dnaEvidence) matchNote(ctx context.Context, o DNAMatchOptions, association resource.Object, private bool) (string, string, error) {
	notes := resource.Notes
	if o.Note == "" {
		text := *o.Segments
		note := resource.NewNote(endpoint.DNANoteType, text, nil)
		note["private"] = private
		step, err := Create(notes, note)
		if err != nil {
			return "", "", err
		}
		e.add(step)
		return step.After.Str("handle"), text, nil
	}
	note, err := e.lookup.Find(ctx, notes, o.Note)
	if err != nil {
		return "", "", err
	}
	target, text := note.Str("handle"), note.Obj("text").Str("string")
	if o.Action != "edit" {
		return target, text, nil
	}
	if err := e.citedNote(ctx, association, target); err != nil {
		return "", "", err
	}
	text = *o.Segments
	after, err := resource.ApplyPatch(notes, note, resource.Object{"text": map[string]any{"string": text}})
	if err != nil {
		return "", "", err
	}
	if len(resource.Changes(note, after)) > 0 {
		e.add(Step{Type: notes, Before: note, After: after, Ref: "note:" + o.Note})
	}
	return target, text, nil
}

// citedNote requires an edited note to be one native match analysis reads.
func (e *dnaEvidence) citedNote(ctx context.Context, association resource.Object, handle string) error {
	notes, err := e.chainNotes(ctx, association)
	if err != nil || slices.ContainsFunc(notes, func(note DNAMatchNote) bool { return note.Handle == handle }) {
		return err
	}
	return fault.InvalidInput(errors.New("--note is not attached to the selected association or its citations"))
}

// chainNotes lists association notes, then citation notes, as native match
// analysis reads them.
func (e *dnaEvidence) chainNotes(ctx context.Context, association resource.Object) ([]DNAMatchNote, error) {
	notes := []DNAMatchNote{}
	for _, handle := range handleList(association, "note_list") {
		notes = append(notes, DNAMatchNote{Handle: handle})
	}
	for _, citationHandle := range handleList(association, "citation_list") {
		citation, err := e.record(ctx, resource.Citations, citationHandle)
		if err != nil {
			return nil, err
		}
		for _, handle := range handleList(citation, "note_list") {
			notes = append(notes, DNAMatchNote{Handle: handle, Citation: citation.Str("gramps_id")})
		}
	}
	return notes, nil
}

func handleList(record resource.Object, key string) []string {
	handles := []string{}
	items, _ := record[key].([]any)
	for _, item := range items {
		if handle, ok := item.(string); ok {
			handles = append(handles, handle)
		}
	}
	return handles
}

// notes counts the segments native match analysis parses from each note it
// reads for the association, reusing the analysis of the target note. A note
// the parser fails on is refused, since the person's match list would fail.
func (e *dnaEvidence) notes(ctx context.Context, association resource.Object, target string, analysis *endpoint.DNAAnalysis) ([]DNAMatchNote, error) {
	notes, err := e.chainNotes(ctx, association)
	if err != nil {
		return nil, err
	}
	for i, note := range notes {
		record, err := e.record(ctx, resource.Notes, note.Handle)
		if err != nil {
			return nil, err
		}
		notes[i].GrampsID = record.Str("gramps_id")
		if note.Handle == target && analysis != nil {
			notes[i].Segments = analysis.Segments
			continue
		}
		parsed, err := e.analyze(ctx, record.Obj("text").Str("string"))
		if err != nil {
			return nil, fmt.Errorf("note %s read by the DNA association: %w", record.Str("gramps_id"), err)
		}
		notes[i].Segments = parsed.Segments
	}
	return notes, nil
}

// citation creates a citation of Source or finds the selected Citation.
func (e *dnaEvidence) citation(ctx context.Context, p DNAProvenance, private bool) (string, error) {
	citations := resource.Citations
	if p.Source == "" {
		citation, err := e.lookup.Find(ctx, citations, p.Citation)
		if err != nil {
			return "", err
		}
		return citation.Str("handle"), nil
	}
	source, err := e.lookup.Find(ctx, resource.Sources, p.Source)
	if err != nil {
		return "", err
	}
	step, err := Create(citations, resource.Object{"_class": "Citation", "source_handle": source.Str("handle"), "page": p.Page, "private": private, "attribute_list": []any{}, "note_list": []any{}})
	if err != nil {
		return "", err
	}
	e.add(step)
	return step.After.Str("handle"), nil
}

type YDNAOptions struct {
	Person         string
	Clear          bool
	SNPs           string
	AttributeIndex int // -1 selects the only Y-DNA attribute when clearing
	Provenance     DNAProvenance
	Private        *bool
	Expect         string
	DryRun         bool
}

func (o YDNAOptions) Validate() error {
	return fault.InvalidInput(o.validate())
}

func (o YDNAOptions) validate() error {
	if o.Clear {
		if o.SNPs != "" || o.Private != nil || o.Provenance != (DNAProvenance{}) {
			return errors.New("clear-ydna selects an attribute only")
		}
	} else {
		if !o.Provenance.selected() {
			return errors.New("select --citation or --source to cite the result")
		}
		if err := o.Provenance.validate(); err != nil {
			return err
		}
		if err := endpoint.ValidateYDNA(o.SNPs).Err(); err != nil {
			return err
		}
	}
	return planmodel.ValidateReviewHash(o.Expect)
}

// YDNA sets or clears the person's first Y-DNA attribute, which native yclade
// analysis reads, and reports that analysis after the write. The typed write
// is trusted as stored, so a failed analysis read is reported in NativeError
// without making the write unverified. Replacing a value requires explicit
// attribute selection.
func (runtime Runtime) YDNA(ctx context.Context, o YDNAOptions) (DNAResult, error) {
	if err := o.Validate(); err != nil {
		return DNAResult{}, err
	}
	var person string
	result, err := runtime.ApplyReviewedMutation(ctx, Review{Expect: o.Expect, DryRun: o.DryRun}, "person, citation or tree changed since review; no write sent", func(ctx context.Context, client *gramps.Client) (MutationPlan, string, error) {
		var plan MutationPlan
		var err error
		plan, person, err = prepareYDNA(ctx, client, o)
		if err != nil {
			return plan, "", err
		}
		hash, err := MutationReviewHash(ctx, client, plan)
		return plan, hash, err
	})
	out := DNAResult{MutationResult: result}
	if !o.Clear {
		out.Validation = endpoint.ValidateYDNA(o.SNPs)
	}
	if err != nil || result.Preview != nil {
		return out, err
	}
	ctx, cancel := VerificationContext(ctx)
	defer cancel()
	native, _, err := endpoint.DNAData(ctx, runtime.Client(), "handle:"+person, "ydna", endpoint.DNAOptions{IncludeRaw: true})
	if err != nil {
		out.NativeError = err.Error()
		return out, nil
	}
	out.Native = native.Result
	return out, nil
}

func prepareYDNA(ctx context.Context, client *gramps.Client, o YDNAOptions) (MutationPlan, string, error) {
	lookup := resource.NewLookup(client)
	people := resource.People
	evidence := dnaEvidence{lookup: lookup, client: client, planned: map[string]resource.Object{}}
	var handle string
	plan, err := PlanPrepared(ctx, lookup, MutationInput{Kind: people, Ref: o.Person}, func(ctx context.Context, lookup *resource.Lookup, person resource.Object) (resource.Object, error) {
		handle = person.Str("handle")
		attributes, _, err := person.ObjectsField("attribute_list")
		if err != nil {
			return nil, err
		}
		existing := []int{}
		for i, attribute := range attributes {
			if resource.AttributeType(attribute) == endpoint.YDNAAttribute {
				existing = append(existing, i)
			}
		}
		list, _ := person["attribute_list"].([]any)
		if o.Clear {
			index, err := selectIndex(o.AttributeIndex, existing, "Y-DNA attribute", "--attribute-index")
			if err != nil {
				return nil, err
			}
			person["attribute_list"] = slices.Delete(slices.Clone(list), index, index+1)
			return person, nil
		}
		value := endpoint.ValidateYDNA(o.SNPs).Value
		var attribute resource.Object
		if len(existing) == 0 {
			if o.AttributeIndex >= 0 {
				return nil, fault.InvalidInput(errors.New("the person has no Y-DNA attribute to select"))
			}
			attribute = resource.NewAttribute(people, endpoint.YDNAAttribute, value)
			attribute["private"], attribute["citation_list"], attribute["note_list"] = o.Private != nil && *o.Private, []any{}, []any{}
			person["attribute_list"] = append(list, map[string]any(attribute))
		} else {
			if o.AttributeIndex != existing[0] {
				return nil, fault.InvalidInput(fmt.Errorf("native analysis reads the Y-DNA attribute at index %d; select it with --attribute-index to replace its value", existing[0]))
			}
			attribute = attributes[existing[0]]
			attribute["value"] = value
			if o.Private != nil {
				attribute["private"] = *o.Private
			}
		}
		citation, err := evidence.citation(ctx, o.Provenance, o.Private != nil && *o.Private)
		if err != nil {
			return nil, err
		}
		return person, resource.EditHandleList(attribute, "citation_list", []string{citation}, nil)
	})
	if err != nil {
		return plan, "", err
	}
	return evidence.precede(plan), handle, nil
}
