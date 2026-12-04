package audit

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// AuditFinding is one finding in audit run output: its identity and rule, which of the rule's cases it is when the rule distinguishes them, how it was reviewed, the records it names, the rule's evidence and the suggested next step. Acceptance is present only for accepted findings shown with an acceptance file, and reopened ones. Details stay an Object: each rule reports its own evidence, task annotations extend it, and saved runs decode it.
type AuditFinding struct {
	ID         string             `json:"id"`
	Rule       RuleID             `json:"rule"`
	Kind       string             `json:"kind"`
	Class      string             `json:"class,omitempty"`
	Acceptance *FindingAcceptance `json:"acceptance,omitempty"`
	Records    []FindingRecord    `json:"records"`
	Details    resource.Object    `json:"details"`
	Suggestion string             `json:"suggestion"`
}

// FindingRecord is a record a finding names, with the content hash an acceptance binds and the field path the finding concerns.
type FindingRecord struct {
	RecordLabel
	RecordHash string `json:"record_hash"`
	Path       string `json:"path"`
}

// FindingAcceptance is a finding's recorded review: accepted, or reopened with the records changed since.
type FindingAcceptance struct {
	Status  string   `json:"status"`
	Reason  string   `json:"reason"`
	Changed []string `json:"changed,omitzero"`
}

// DecodeRunFindings returns the findings of audit run JSON in output order,
// decoding each finding strictly.
func DecodeRunFindings(data []byte) ([]AuditFinding, error) {
	var run struct {
		Records []json.RawMessage `json:"records"`
	}
	if err := jsoninput.Decode(data, &run); err != nil {
		return nil, err
	}
	if run.Records == nil {
		return nil, errors.New("records must be a list of findings")
	}
	findings := make([]AuditFinding, len(run.Records))
	for i, record := range run.Records {
		if err := jsoninput.DecodeStrict(record, &findings[i]); err != nil {
			return nil, fmt.Errorf("records[%d]: %w", i, err)
		}
	}
	return findings, nil
}

type auditReporter struct {
	data     *auditData
	all      bool
	rules    []auditRule
	findings []AuditFinding
	// Built on first use; records do not change during a report.
	mediaMetadataScope map[string]bool
	transcriptions     map[string]transcriptionCoverage
	hashes             map[string]string
}

func (r *auditReporter) enabled(id RuleID) bool {
	return slices.ContainsFunc(r.rules, func(rule auditRule) bool { return rule.ID == id })
}

func (r *auditReporter) add(rule auditRule, records []resource.RecordSnapshot, path string, details resource.Object) error {
	slices.SortFunc(records, func(a, b resource.RecordSnapshot) int {
		return strings.Compare(auditKey(a.Type, a.Record.Str("handle")), auditKey(b.Type, b.Record.Str("handle")))
	})
	refs := []FindingRecord{}
	identity := string(rule.ID) + "/" + path
	if rule.identity != nil {
		identity += "/" + rule.identity(details)
	}
	for _, snapshot := range records {
		key := auditKey(snapshot.Type, snapshot.Record.Str("handle"))
		selector, err := memo(&r.hashes, key, func() (string, error) { return resource.ItemSelector(snapshot.Record) })
		if err != nil {
			return err
		}
		refs = append(refs, FindingRecord{RecordLabel: auditRecord(snapshot.Type, snapshot.Record), RecordHash: selector, Path: path})
		identity += "/" + key
	}
	sum := sha256.Sum256([]byte(identity))
	finding := AuditFinding{ID: fmt.Sprintf("sha256:%x", sum), Rule: rule.ID, Kind: rule.Kind, Records: refs, Details: details, Suggestion: rule.Suggestion}
	if rule.class != nil {
		finding.Class = rule.class(details)
	}
	r.findings = append(r.findings, finding)
	return nil
}

// memo returns the value cached under key, computing and caching it on first use.
func memo(cache *map[string]string, key string, compute func() (string, error)) (string, error) {
	if value, ok := (*cache)[key]; ok {
		return value, nil
	}
	value, err := compute()
	if err != nil {
		return "", err
	}
	if *cache == nil {
		*cache = map[string]string{}
	}
	(*cache)[key] = value
	return value, nil
}

// Report is an audit run: its findings with their count and total, the transaction and tree read, the scope and rules, counts of the records inspected, read as context and found by rule and by each rule's classes, the coverage of text-bearing media, and the use of an acceptance file. A summary omits the findings and keeps the rest.
type Report struct {
	Records               []AuditFinding     `json:"records,omitzero"`
	Count                 int                `json:"count"`
	Total                 int                `json:"total"`
	Complete              bool               `json:"complete"`
	ScopeComplete         bool               `json:"scope_complete"`
	Transaction           string             `json:"transaction"`
	Tree                  resource.Object    `json:"tree"`
	Scope                 ReportScope        `json:"scope"`
	Rules                 []string           `json:"rules"`
	RuleCounts            map[RuleID]int     `json:"rule_counts"`
	ClassCounts           ClassCounts        `json:"class_counts"`
	Inspected             map[string]int     `json:"inspected"`
	Context               map[string]int     `json:"context"`
	TranscriptionCoverage map[string]int     `json:"transcription_coverage"`
	Acceptance            *AcceptanceSummary `json:"acceptance,omitempty"`
}

// ClassCounts counts the findings of each rule that distinguishes classes, by class.
type ClassCounts map[RuleID]map[string]int

// AcceptanceSummary is how an audit used an acceptance file: its entries, the findings it accepted (by rule) and reopened, whether accepted findings are shown, and for a whole-tree audit the entries no finding matches any more.
type AcceptanceSummary struct {
	Entries            int               `json:"entries"`
	Accepted           int               `json:"accepted"`
	Reopened           int               `json:"reopened"`
	AcceptedRuleCounts map[RuleID]int    `json:"accepted_rule_counts"`
	AcceptedShown      bool              `json:"accepted_shown"`
	Stale              []StaleAcceptance `json:"stale,omitzero"`
}

// report returns the audit result and its listed findings.
func (d *auditData) report(options AuditOptions) (Report, []AuditFinding, error) {
	r := &auditReporter{data: d, all: options.All, rules: selectRules(options.Rules), findings: []AuditFinding{}, transcriptions: map[string]transcriptionCoverage{}}
	counts, context, coverage, err := r.inspectRecords()
	if err != nil {
		return Report{}, nil, err
	}
	for _, rule := range r.rules {
		if rule.scan == nil {
			continue
		}
		if err := rule.scan(r, rule, r.adder(rule, resource.RecordSnapshot{})); err != nil {
			return Report{}, nil, err
		}
	}
	slices.SortFunc(r.findings, func(a, b AuditFinding) int {
		if order := strings.Compare(string(a.Rule), string(b.Rule)); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	byRule, byClass := map[RuleID]int{}, ClassCounts{}
	findings := []AuditFinding{}
	var acceptance *AcceptanceSummary
	var index auditAcceptanceIndex
	if options.Accepted != nil {
		acceptance = &AcceptanceSummary{Entries: len(options.Accepted.Accepted), AcceptedRuleCounts: map[RuleID]int{}, AcceptedShown: options.ShowAccepted}
		index = options.Accepted.index()
	}
	for _, finding := range r.findings {
		if acceptance != nil {
			status, entry, changed := index.acceptanceStatus(finding)
			switch status {
			case "accepted":
				acceptance.Accepted++
				acceptance.AcceptedRuleCounts[finding.Rule]++
				if !options.ShowAccepted {
					continue
				}
				finding.Acceptance = &FindingAcceptance{Status: status, Reason: entry.Reason}
			case "reopened":
				acceptance.Reopened++
				finding.Acceptance = &FindingAcceptance{Status: status, Reason: entry.Reason, Changed: changed}
			}
		}
		byRule[finding.Rule]++
		if finding.Class != "" {
			if byClass[finding.Rule] == nil {
				byClass[finding.Rule] = map[string]int{}
			}
			byClass[finding.Rule][finding.Class]++
		}
		findings = append(findings, finding)
	}
	if acceptance != nil && options.All {
		acceptance.Stale = options.Accepted.staleEntries(r)
	}
	total := len(findings)
	if options.Limit > 0 && total > options.Limit {
		findings = findings[:options.Limit]
	}
	report := Report{
		Records: findings, Count: len(findings), Total: total, Complete: len(findings) == total, ScopeComplete: true,
		Rules: r.ruleIDs(), RuleCounts: byRule, ClassCounts: byClass, Inspected: counts, Context: context, TranscriptionCoverage: coverage, Acceptance: acceptance,
	}
	return report, findings, nil
}

func (r *auditReporter) inspectRecords() (map[string]int, map[string]int, map[string]int, error) {
	counts, context := map[string]int{}, map[string]int{}
	coverage := map[string]int{"declared_checked": 0, "unverified_text": 0, "no_text_note": 0}
	for key, snapshot := range r.data.records {
		if !r.data.inspect[key] {
			context[snapshot.Type.Name]++
		}
	}
	for snapshot := range r.data.inspected() {
		counts[snapshot.Type.Name]++
		if snapshot.Type == resource.Media && textBearingMedia(snapshot.Record) {
			coverage[r.transcription(snapshot.Record).status]++
		}
		for _, rule := range r.rules {
			if rule.record == nil || rule.collection != snapshot.Type {
				continue
			}
			if err := rule.record(r, snapshot.Record, r.adder(rule, snapshot)); err != nil {
				return nil, nil, nil, err
			}
		}
	}
	return counts, context, coverage, nil
}

func (r *auditReporter) ruleIDs() []string {
	ids := []string{}
	for _, rule := range r.rules {
		ids = append(ids, string(rule.ID))
	}
	slices.Sort(ids)
	return ids
}

// adder binds findings to rule. Record checks report about snapshot unless
// they name the records; scans always name them.
func (r *auditReporter) adder(rule auditRule, snapshot resource.RecordSnapshot) findingAdder {
	return func(path string, details resource.Object, records ...resource.RecordSnapshot) error {
		if len(records) == 0 && snapshot.Record != nil {
			records = []resource.RecordSnapshot{snapshot}
		}
		return r.add(rule, records, path, details)
	}
}

var (
	auditGenericLocator = regexp.MustCompile(`(?i)^(?:RootsWeb;.*Baptismal Register|Institut Généalogique Drouin;.*Drouin Collection; Author:.*)$`)
	auditCheckedText    = regexp.MustCompile(`(?i)\b(verified (?:source |selected |excerpt |relevant |partial |field )*transcription|(?:visually|manually|independently) (?:re)?(?:checked|inspected)|original[^.\n]{0,60}\b(?:visually |independently |manually )?(?:re)?inspected|(?:re)?checked against (?:the |its )?(?:original|scan|image|visible|rendered))\b`)
	auditCheckedHeader  = regexp.MustCompile(`(?i)^(?:checked relevant original text\b|verified text extraction\b[^\n]{0,300}\bchecked in reading order\b)`)
	auditTextDirective  = regexp.MustCompile(`(?i)\b(no|not|never|unchecked|unverified|needs?|requires?|next|should|must|attach|create|obtain|please|missing|(?:will|would|may|might|can|could|to)\s+be)\b`)
	auditHTTPURL        = regexp.MustCompile(`https?://[^\s<>"']+`)
	auditNewspaperImage = regexp.MustCompile(`^/image/[0-9]+/?$`)
	auditNameEmbedded   = regexp.MustCompile(`["“”„()]`)
	auditNameMarker     = regexp.MustCompile(`[*+†✝✞✟]`)
	auditDirectNote     = regexp.MustCompile(`^note_list\[\d+\]$`)
	auditYearList       = regexp.MustCompile(`^[0-9]{4}(?:(?:[\s\p{Z}]+|[\s\p{Z}]*,[\s\p{Z}]*)[0-9]{4})+$`)
)

func checkEventUncited(_ *auditReporter, record resource.Object, add findingAdder) error {
	if len(resource.HandleValues(record, "citation_list")) > 0 {
		return nil
	}
	return add("citation_list", resource.Object{"type": record.Str("type"), "date": dates.DateText(record.Obj("date")), "place_handle": record.Str("place")})
}

func checkEventPlaceEmpty(_ *auditReporter, record resource.Object, add findingAdder) error {
	if strings.TrimSpace(record.Str("place")) != "" {
		return nil
	}
	return add("place", resource.Object{"type": record.Str("type"), "date": dates.DateText(record.Obj("date")), "description": record.Str("description"), "citation_count": len(resource.HandleValues(record, "citation_list"))})
}

func checkEventDateYearList(_ *auditReporter, record resource.Object, add findingAdder) error {
	date := record.Obj("date")
	text := date.Str("text")
	if !dates.TextOnly(date) || !auditYearList.MatchString(strings.TrimSpace(text)) {
		return nil
	}
	return add("date.text", resource.Object{"type": record.Str("type"), "date": text})
}

func checkPersonEvidence(r *auditReporter, record resource.Object, add findingAdder) error {
	citations := []string{}
	if err := resource.VisitReferences(record, resource.Type{}, func(kind resource.Type, handle string) error {
		if kind == resource.Citations {
			citations = append(citations, handle)
		}
		return nil
	}); err != nil {
		return err
	}
	for _, handle := range resource.ReferenceHandles(record, "event_ref_list") {
		citations = append(citations, resource.HandleValues(r.data.get(resource.Events, handle), "citation_list")...)
	}
	if len(citations) > 0 {
		return nil
	}
	return add("citation_list", resource.Object{"family_evidence_not_excluded": true})
}

func checkPersonAlternateRedundant(_ *auditReporter, record resource.Object, add findingAdder) error {
	_, count, err := resource.WithoutRedundantAlternateNames(record)
	if err != nil || count == 0 {
		return err
	}
	return add("alternate_names", resource.Object{"name": resource.NameText(record.Obj("primary_name")), "alternate_count": count})
}

type personName struct {
	path    string
	name    resource.Object
	details resource.Object
}

// personNames lists the primary and alternate names with their finding details.
func personNames(record resource.Object) ([]personName, error) {
	names := []personName{{path: "primary_name", name: record.Obj("primary_name")}}
	for i, name := range resource.List(record["alternate_names"]) {
		names = append(names, personName{path: fmt.Sprintf("alternate_names[%d]", i), name: name})
	}
	for i := range names {
		names[i].details = resource.Object{"name": resource.NameText(names[i].name)}
		if names[i].path != "primary_name" {
			selector, err := resource.ItemSelector(names[i].name)
			if err != nil {
				return nil, err
			}
			names[i].details["selector"] = selector
		}
	}
	return names, nil
}

// checkPersonNameFields reports each primary or alternate name with a field
// that pattern matches, listing those fields.
func checkPersonNameFields(pattern *regexp.Regexp) func(*auditReporter, resource.Object, findingAdder) error {
	return func(_ *auditReporter, record resource.Object, add findingAdder) error {
		names, err := personNames(record)
		if err != nil {
			return err
		}
		for _, item := range names {
			if fields := nameFields(item.name, pattern); len(fields) > 0 {
				item.details["fields"] = fields
				if err := add(item.path, item.details); err != nil {
					return err
				}
			}
		}
		return nil
	}
}

func checkCitationImageReference(r *auditReporter, record resource.Object, add findingAdder) error {
	urls := r.data.imageReferences(record)
	if len(urls) == 0 {
		return nil
	}
	return add("media_list", resource.Object{"urls": urls, "relevance_and_access_not_checked": true, "other_attachments_require_search": true})
}

func checkCitationLocatorEmpty(_ *auditReporter, record resource.Object, add findingAdder) error {
	if strings.TrimSpace(record.Str("page")) != "" {
		return nil
	}
	return add("page", resource.Object{"notes_may_supply_locator": len(resource.HandleValues(record, "note_list")) > 0})
}

func checkCitationLocatorGeneric(r *auditReporter, record resource.Object, add findingAdder) error {
	page := strings.TrimSpace(record.Str("page"))
	if page == "" || !r.data.genericLocator(record) {
		return nil
	}
	return add("page", resource.Object{"page": page})
}

func checkMediaTitle(_ *auditReporter, record resource.Object, add findingAdder) error {
	if strings.TrimSpace(record.Str("desc")) != "" {
		return nil
	}
	return add("desc", resource.Object{"path": record.Str("path")})
}

func checkMediaUnattached(r *auditReporter, record resource.Object, add findingAdder) error {
	if len(r.data.owners[auditKey(resource.Media, record.Str("handle"))]) > 0 {
		return nil
	}
	return add("backlinks", resource.Object{"path": record.Str("path")})
}

func checkMediaMetadata(r *auditReporter, record resource.Object, add findingAdder) error {
	if r.mediaMetadataScope == nil {
		scope, err := r.data.metadataMediaScope(r.all)
		if err != nil {
			return err
		}
		r.mediaMetadataScope = scope
	}
	if !r.mediaMetadataScope[auditKey(resource.Media, record.Str("handle"))] {
		return nil
	}
	context, details := r.data.mediaMetadata(record)
	if details == nil {
		return nil
	}
	return add("metadata", details, context...)
}

func textBearingMedia(record resource.Object) bool {
	return strings.HasPrefix(record.Str("mime"), "image/") || record.Str("mime") == "application/pdf"
}

func checkMediaTranscription(r *auditReporter, record resource.Object, add findingAdder) error {
	if !textBearingMedia(record) {
		return nil
	}
	coverage := r.transcription(record)
	if coverage.status == "declared_checked" {
		return nil
	}
	return add("note_list", resource.Object{"status": coverage.status, "text_notes": coverage.notes, "content_requires_visual_review": true})
}

func checkNoteImportDate(r *auditReporter, record resource.Object, add findingAdder) error {
	details := r.data.importDate(record)
	if details == nil {
		return nil
	}
	return add("text.string", details)
}

func checkNoteHTMLEntities(_ *auditReporter, record resource.Object, add findingAdder) error {
	text := record.Obj("text").Str("string")
	if len(resource.HTMLEntities(text)) == 0 {
		return nil
	}
	return add("text.string", resource.Object{"excerpt": resource.Shorten(text, 200)})
}

func (d *auditData) imageReferences(citation resource.Object) []string {
	source := d.get(resource.Sources, citation.Str("source_handle"))
	if len(resource.ReferenceHandles(citation, "media_list"))+len(resource.ReferenceHandles(source, "media_list")) > 0 {
		return nil
	}
	text := citation.Str("page") + "\n" + source.Str("pubinfo")
	urls := append(resource.OriginalURLs(citation), resource.OriginalURLs(source)...)
	for _, record := range []resource.Object{citation, source} {
		for _, handle := range resource.HandleValues(record, "note_list") {
			text += "\n" + d.get(resource.Notes, handle).Obj("text").Str("string")
		}
	}
	urls = append(urls, auditHTTPURL.FindAllString(text, -1)...)
	result := []string{}
	for _, raw := range urls {
		raw = strings.TrimRight(raw, ".,;)]}")
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Hostname() == "" || parsed.Scheme != "http" && parsed.Scheme != "https" {
			continue
		}
		paths := []string{parsed.Path}
		for _, name := range []string{"fileName", "filename", "file"} {
			paths = append(paths, parsed.Query().Get(name))
		}
		host := strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
		image := host == "newspapers.com" && auditNewspaperImage.MatchString(parsed.Path)
		for _, path := range paths {
			for _, suffix := range []string{".pdf", ".jpg", ".jpeg", ".png", ".tif", ".tiff", ".gif", ".webp"} {
				image = image || strings.HasSuffix(strings.ToLower(path), suffix)
			}
		}
		if image && !slices.Contains(result, raw) {
			result = append(result, raw)
		}
	}
	slices.Sort(result)
	return result
}

func (d *auditData) genericLocator(citation resource.Object) bool {
	page := strings.TrimSpace(citation.Str("page"))
	if page == "" {
		return true
	}
	source := d.get(resource.Sources, citation.Str("source_handle"))
	return page == strings.TrimSpace(source.Str("title")) || page == strings.TrimSpace(source.Str("author")) || auditGenericLocator.MatchString(page)
}

type transcriptionCoverage struct {
	status string
	notes  []transcriptionNote
}

// transcriptionNote is a text note of a media record, and whether it declares its text checked.
type transcriptionNote struct {
	RecordLabel
	DeclaredChecked bool `json:"declared_checked"`
}

// transcription classifies a media record's text notes once per report.
func (r *auditReporter) transcription(media resource.Object) transcriptionCoverage {
	key := media.Str("handle")
	if coverage, ok := r.transcriptions[key]; ok {
		return coverage
	}
	status, notes := r.data.transcription(media)
	r.transcriptions[key] = transcriptionCoverage{status, notes}
	return r.transcriptions[key]
}

func (d *auditData) transcription(media resource.Object) (string, []transcriptionNote) {
	handles := resource.HandleValues(media, "note_list")
	for _, owner := range d.owners[auditKey(resource.Media, media.Str("handle"))] {
		if owner.Type == resource.Citations {
			handles = append(handles, resource.HandleValues(d.get(resource.Citations, owner.Handle), "note_list")...)
		}
	}
	status, notes, seen := "no_text_note", []transcriptionNote{}, map[string]bool{}
	for _, handle := range handles {
		if seen[handle] {
			continue
		}
		seen[handle] = true
		note := d.get(resource.Notes, handle)
		text := strings.TrimSpace(note.Obj("text").Str("string"))
		kind := strings.ToLower(note.Str("type"))
		// An acquisition instruction mentioning a future verified transcript is
		// not a declaration that checked text is already present. Restrict the
		// declaration to the note's introductory passage, retaining the full note
		// for the caller's visual review rather than interpreting its genealogy.
		head := []rune(text)
		if len(head) > 400 {
			head = head[:400]
		}
		intro := string(head)
		match := auditCheckedText.FindStringIndex(intro)
		if header := auditCheckedHeader.FindStringIndex(intro); header != nil && (match == nil || header[0] < match[0]) {
			match = header
		}
		declared := match != nil && !auditTextDirective.MatchString(intro[:match[1]])
		typed := strings.Contains(kind, "transcript") || kind == "source text"
		candidate := text != "" && (typed || declared && strings.Contains(strings.ToLower(intro), "transcri"))
		if !candidate {
			continue
		}
		if declared {
			status = "declared_checked"
		} else if status != "declared_checked" {
			status = "unverified_text"
		}
		notes = append(notes, transcriptionNote{RecordLabel: auditRecord(resource.Notes, note), DeclaredChecked: declared})
	}
	return status, notes
}

// nameFields reports the name fields, surname prefixes included, that pattern matches.
func nameFields(name resource.Object, pattern *regexp.Regexp) resource.Object {
	fields := resource.Object{}
	for _, key := range []string{"title", "first_name", "call", "suffix"} {
		if value := name.Str(key); pattern.MatchString(value) {
			fields[key] = value
		}
	}
	for i, surname := range resource.List(name["surname_list"]) {
		for _, key := range []string{"prefix", "surname"} {
			if value := surname.Str(key); pattern.MatchString(value) {
				fields[fmt.Sprintf("surname_list[%d].%s", i, key)] = value
			}
		}
	}
	return fields
}

// dateOwner is an owner of an import-date note, with its native date when it is a dated record holding the note directly.
type dateOwner struct {
	resource.RecordRef
	Date  *string `json:"date,omitempty"`
	Issue string  `json:"issue,omitempty"`
}

// importDate compares a note holding only an import's original date with its
// owners' native dates. It returns nil unless the whole note is such a date.
// Only a note whose every owner is a dated record holding it directly, with
// the same native date, duplicates its owners.
func (d *auditData) importDate(note resource.Object) resource.Object {
	text := strings.TrimSpace(note.Obj("text").Str("string"))
	raw, found := strings.CutPrefix(text, collection.OriginalDatePrefix)
	if !found || raw == "" || strings.Contains(raw, "\n") {
		return nil
	}
	details := resource.Object{"code": raw}
	original := collection.OriginalDate(raw)
	if original == nil {
		details["relation"] = "not_plain_date"
		return details
	}
	handle := note.Str("handle")
	owners := []dateOwner{}
	relation := duplicateOwnerDate
	for _, owner := range d.owners[auditKey(resource.Notes, handle)] {
		entry := d.importDateOwner(owner, handle, original)
		if relation == duplicateOwnerDate && entry.Issue != "" {
			relation = entry.Issue
		}
		owners = append(owners, entry)
	}
	if len(owners) == 0 {
		relation = "no_dated_owner"
	} else if relation == duplicateOwnerDate && !plainImportDateNote(note) {
		relation = "note_metadata"
	}
	details["relation"] = relation
	details["owners"] = owners
	return details
}

const duplicateOwnerDate = "duplicates_owner_date"

func (d *auditData) importDateOwner(owner resource.Reference, handle string, original resource.Object) dateOwner {
	record := d.get(owner.Type, owner.Handle)
	entry := dateOwner{RecordRef: resource.RefOf(owner.Type, record)}
	entry.Handle = owner.Handle
	paths := resource.ReferenceLocations(record, resource.Notes, handle)
	switch {
	case owner.Type != resource.Events && owner.Type != resource.Citations,
		len(paths) == 0 || slices.ContainsFunc(paths, func(path string) bool { return !auditDirectNote.MatchString(path) }):
		entry.Issue = "other_owner"
	case len(paths) > 1:
		entry.Issue = "repeated_owner_link"
	default:
		date := record.Obj("date")
		text := dates.DateText(date)
		entry.Date = &text
		if !dates.SameStructuredDate(date, original) {
			entry.Issue = "differs_from_owner_date"
		}
	}
	return entry
}

func plainImportDateNote(note resource.Object) bool {
	if note.Str("type") != "General" || note["private"] != nil && note["private"] != false || note["format"] != nil && note.Str("format") != "0" {
		return false
	}
	tags, _, tagErr := note.ArrayField("tag_list")
	styles, _, styleErr := note.Obj("text").ArrayField("tags")
	return len(tags) == 0 && len(styles) == 0 && tagErr == nil && styleErr == nil
}

// scanNoteTypeVariants groups inspected note types that differ only by case or spacing.
func scanNoteTypeVariants(r *auditReporter, _ auditRule, add findingAdder) error {
	groups := map[string]map[string][]string{}
	for snapshot := range r.data.inspected(resource.Notes) {
		name := snapshot.Record.Str("type")
		normalized := noteType(snapshot.Record)
		if groups[normalized] == nil {
			groups[normalized] = map[string][]string{}
		}
		groups[normalized][name] = append(groups[normalized][name], snapshot.Record.Str("gramps_id"))
	}
	for _, normalized := range slices.Sorted(maps.Keys(groups)) {
		variants := groups[normalized]
		if len(variants) < 2 {
			continue
		}
		counts, examples := resource.Object{}, resource.Object{}
		for _, name := range slices.Sorted(maps.Keys(variants)) {
			ids := variants[name]
			slices.Sort(ids)
			counts[name] = len(ids)
			examples[name] = ids[:min(3, len(ids))]
		}
		if err := add("type", resource.Object{"normalized_type": normalized, "counts": counts, "examples": examples}); err != nil {
			return err
		}
	}
	return nil
}

// noteTypeVariantIdentity binds a finding to its set of spellings, so a new or
// retired spelling is reviewed afresh rather than staying accepted.
func noteTypeVariantIdentity(details resource.Object) string {
	return fmt.Sprintf("%q", slices.Sorted(maps.Keys(details.Obj("counts"))))
}

// noteType normalizes a note type's letter case and spacing for comparison.
func noteType(note resource.Object) string {
	return strings.ToLower(strings.Join(strings.Fields(note.Str("type")), " "))
}
