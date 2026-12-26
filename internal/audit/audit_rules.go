package audit

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
)

// RuleID names a registered audit rule. Finding IDs derive from it.
type RuleID string

const (
	RuleEventUncited             RuleID = "event-uncited"
	RuleEventPlaceEmpty          RuleID = "event-place-empty"
	RuleEventDateYearList        RuleID = "event-date-year-list"
	RuleEventAgeConflict         RuleID = "event-age-conflict"
	RulePersonParentageUncited   RuleID = "person-parentage-uncited"
	RuleResidenceOverlap         RuleID = "residence-overlap"
	RulePersonEvidenceEmpty      RuleID = "person-evidence-empty"
	RulePersonNameMarker         RuleID = "person-name-marker"
	RulePersonNameEmbedded       RuleID = "person-name-embedded"
	RulePersonAlternateRedundant RuleID = "person-alternate-name-redundant"
	RuleCitationLocatorEmpty     RuleID = "citation-locator-empty"
	RuleCitationLocatorGeneric   RuleID = "citation-locator-generic"
	RuleCitationImageReference   RuleID = "citation-image-reference"
	RuleMediaTitleEmpty          RuleID = "media-title-empty"
	RuleMediaMetadataReview      RuleID = "media-metadata-review"
	RuleMediaUnattached          RuleID = "media-unattached"
	RuleMediaTranscriptionReview RuleID = "media-transcription-review"
	RuleNoteHTMLEntities         RuleID = "note-html-entities"
	RuleNoteImportDate           RuleID = "note-import-date"
	RuleNoteTypeVariant          RuleID = "note-type-variant"
	RuleNoteDuplicate            RuleID = "note-duplicate"
	RuleCitationDuplicate        RuleID = "citation-duplicate"
	RuleSourceDuplicate          RuleID = "source-duplicate"
	RuleMediaDuplicate           RuleID = "media-duplicate"
	RuleEventVitalRepeated       RuleID = "event-vital-repeated"
	RuleEventDuplicate           RuleID = "event-duplicate"
	RuleFamilyEventLinkRepeated  RuleID = resource.FamilyEventLinkRepeated
	RuleFamilyEventLinkMultiple  RuleID = "family-event-link-multiple"
)

type AuditRule struct {
	ID          RuleID `json:"id"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Suggestion  string `json:"suggestion"`
}

// findingAdder records a finding of the running rule about the checked record,
// or about records instead when given.
type findingAdder func(path string, details resource.Object, records ...resource.RecordSnapshot) error

// recordCheck inspects one selected record of its rule's collection.
type recordCheck func(r *auditReporter, record resource.Object, add findingAdder) error

// scanCheck compares records across the selection; collection, when set,
// limits the scan to selected records of that collection.
type scanCheck func(r *auditReporter, rule auditRule, add findingAdder) error

// duplicateCheck reports a group of selected records sharing a duplicate identity.
type duplicateCheck func(r *auditReporter, group []resource.RecordSnapshot, add findingAdder) error

// auditRule registers a rule with its only check: either a record check run on
// every selected record of collection or a scan of the whole selection.
type auditRule struct {
	AuditRule
	collection resource.Type
	record     recordCheck
	scan       scanCheck
	// duplicates marks the rule grouping collection's duplicates for batch merges and reports each group.
	duplicates duplicateCheck
	// identity, when set, distinguishes findings about the same records and path.
	identity func(details resource.Object) string
	// class, when set, names which of the rule's cases a finding is, for
	// rules whose cases are handled differently.
	class func(details resource.Object) string
	// mediaSources reads selected media's source owners and their notes as context in a scoped audit.
	mediaSources bool
	// noteOwners reads authoritative backlinks for selected import-date notes.
	noteOwners bool
}

// detailClass classes findings by a detail the rule reports as text.
func detailClass(field string) func(resource.Object) string {
	return func(details resource.Object) string { return details.Str(field) }
}

// missingMetadataClass classes a media finding by the metadata it lacks.
func missingMetadataClass(details resource.Object) string {
	missing, _ := details["missing"].([]string)
	return strings.Join(missing, "+")
}

// repeatedVitalClass separates import copies splitting one claim from
// repeated events that agree only on the date, or on nothing.
func repeatedVitalClass(details resource.Object) string {
	switch {
	case details["complementary"] == true:
		return "complementary"
	case details["dates_agree"] == true:
		return "dates_agree"
	default:
		return "dates_differ"
	}
}

// auditRules describes observable checks and review heuristics. None
// establishes identity, genealogical proof, transcription accuracy, or
// permission to write.
var auditRules = []auditRule{
	{AuditRule: AuditRule{RuleEventUncited, "structural", "No citation on an event record", "Inspect subject, relationship and reference evidence; attach the citation supporting this event or qualify the unsupported claim."}, collection: resource.Events, record: checkEventUncited, class: detailClass("type")},
	{AuditRule: AuditRule{RuleEventPlaceEmpty, "review", "An event has no recorded place", "Inspect the event's citations, notes and subject evidence for an explicitly stated location. Record only the supported place; a residence, burial site or publication place does not establish where another event occurred. The location may be unknown or inapplicable."}, collection: resource.Events, record: checkEventPlaceEmpty, class: detailClass("type")},
	{AuditRule: AuditRule{RuleEventDateYearList, "review", "An event date is stored as an unsortable list of years", "Check the source. Use separate dated events for distinct observations or a date span when the evidence supports a duration."}, collection: resource.Events, record: checkEventDateYearList},
	{AuditRule: AuditRule{RuleEventAgeConflict, "review", "Age in whole years disagrees with the selected birth and event dates", "Check the event reference's Age attribute or the age statement in the death or burial description against the original. Confirm the dates and the person's identity. For a burial, check when the person died."}, collection: resource.People, record: checkEventAgeConflict, identity: func(details resource.Object) string { return fmt.Sprint(details["reported_age"]) }},
	{AuditRule: AuditRule{RulePersonParentageUncited, "review", "A birth-parent link lacks a citation and the child has a cited birth, baptism or christening", "Check the child's event and family evidence for each named parent. Cite the child link only where the source supports that relationship."}, collection: resource.Families, record: checkParentageUncited},
	{AuditRule: AuditRule{RuleResidenceOverlap, "review", "A person's residences share a date, place and citation but differ in description", "Compare the original entries, addresses, qualifications and roles. A shared citation can cover several observations. Keep distinct residences separate."}, collection: resource.People, record: checkResidenceOverlap},
	{AuditRule: AuditRule{RulePersonEvidenceEmpty, "structural", "No citations on the person, names, or linked event records", "Inspect family and research-note evidence before treating the profile as unsourced."}, collection: resource.People, record: checkPersonEvidence},
	{AuditRule: AuditRule{RulePersonNameMarker, "review", "A birth or death marker such as *, + or † occurs in a name field", "Determine the imported annotation's meaning; preserve it in an appropriate attribute or note before cleaning the name."}, collection: resource.People, record: checkPersonNameFields(auditNameMarker)},
	{AuditRule: AuditRule{RulePersonNameEmbedded, "review", "Quotation marks or parentheses occur within a primary or alternate name field", "Interpret each case: move a nickname to the native nick field and a spelling variant, maiden or married surname to an alternate name, preserving the verbatim imported text in a note before cleaning."}, collection: resource.People, record: checkPersonNameFields(auditNameEmbedded)},
	{AuditRule: AuditRule{RulePersonAlternateRedundant, "review", "Alternate names repeat the primary name without adding information", "Use audit repair to preview removing the redundant alternate names."}, collection: resource.People, record: checkPersonAlternateRedundant},
	{AuditRule: AuditRule{RuleCitationLocatorEmpty, "review", "The citation volume/page field is empty", "Inspect notes, original URLs and media for an existing locator; add the precise entry without inventing details."}, collection: resource.Citations, record: checkCitationLocatorEmpty},
	{AuditRule: AuditRule{RuleCitationLocatorGeneric, "review", "The locator resembles collection-wide import boilerplate", "Identify the particular register, page, entry or image; a collection homepage alone does not locate the claim."}, collection: resource.Citations, record: checkCitationLocatorGeneric},
	{AuditRule: AuditRule{RuleCitationImageReference, "review", "An image/PDF locator has no media attached to its citation or source", "Inspect the link and search existing media before downloading. Determine whether it is relevant evidence, a finding aid or a blank form; preserve available relevant originals and attach checked native text where appropriate."}, collection: resource.Citations, record: checkCitationImageReference},
	{AuditRule: AuditRule{RuleMediaTitleEmpty, "structural", "A media record has no descriptive title", "Inspect the original and its owners; give it a title identifying the record, date, page and subject where known."}, collection: resource.Media, record: checkMediaTitle},
	{AuditRule: AuditRule{RuleMediaMetadataReview, "review", "Media may lack a recorded or qualified date, original filename, or substantive provenance", "Review the original and exactly linked evidence. Preserve native date precision and distinguish the media's date from a represented record, access or publication date. Fill only supported metadata and explicitly document unknown dates, filenames and provenance; supplied or private originals need no individual URL. Declarations are not checked for correctness."}, collection: resource.Media, record: checkMediaMetadata, mediaSources: true, class: missingMetadataClass},
	{AuditRule: AuditRule{RuleMediaUnattached, "structural", "No native owners are visible for a media record", "Recheck authoritative backlinks and identify the intended evidence record before attaching or removing anything."}, collection: resource.Media, record: checkMediaUnattached},
	{AuditRule: AuditRule{RuleMediaTranscriptionReview, "review", "Text-bearing media may lack a declared checked transcription", "View the original first. If relevant text is present, check or create a native transcription on the media or citation; preserve uncertainty and distinguish summaries, translation and OCR."}, collection: resource.Media, record: checkMediaTranscription, class: detailClass("status")},
	{AuditRule: AuditRule{RuleNoteHTMLEntities, "review", "Note text contains decodable semicolon-terminated HTML entities", "Check whether escaping is literal source content. If cleaning it, preserve formatting and adjust Unicode style ranges with the changed text."}, collection: resource.Notes, record: checkNoteHTMLEntities},
	{AuditRule: AuditRule{RuleNoteImportDate, "review", "A note holds only the original date an import kept", "A note whose decoded date matches every owner's native date repeats it; remove such copies after review with notes delete --findings. A date that differs, stays text or has other owners may preserve information: compare it before removal."}, collection: resource.Notes, record: checkNoteImportDate, noteOwners: true, class: detailClass("relation")},
	{AuditRule: AuditRule{RuleNoteTypeVariant, "review", "Note types in use differ only by letter case or spacing", "Choose one spelling for the note type and retype the variants, checking any custom type meaning first."}, scan: scanNoteTypeVariants, identity: noteTypeVariantIdentity},
	{AuditRule: AuditRule{RuleNoteDuplicate, "review", "Substantial exact or normalized note text repeats in a shared evidence context", "Review full text, note types, privacy, styles and all owners; use notes merge --dry-run with an explicit survivor after preserving useful differences."}, collection: resource.Notes, scan: scanDuplicates, duplicates: (*auditReporter).duplicateNotes},
	{AuditRule: AuditRule{RuleCitationDuplicate, "review", "Citations share a source identity, specific locator and equivalent evidence metadata", "Review supported claims and all incoming links; use citations merge --dry-run, retaining distinctions between records and accepting losses only after preservation."}, collection: resource.Citations, scan: scanDuplicates, duplicates: duplicateBasis("equivalent metadata, with normalized import note text")},
	{AuditRule: AuditRule{RuleSourceDuplicate, "review", "Source records have equivalent bibliographic identity and metadata", "Review editions, repositories, publication and citation owners; use sources merge --dry-run if they identify the same source."}, collection: resource.Sources, scan: scanDuplicates, duplicates: duplicateBasis("equivalent metadata, with normalized import note text")},
	{AuditRule: AuditRule{RuleMediaDuplicate, "review", "Media records share a stored checksum and MIME type", "Review original bytes, crops, titles, transcriptions and owners; media merge --dry-run verifies identical originals before a reviewed merge."}, collection: resource.Media, scan: scanDuplicates, duplicates: duplicateBasis("stored checksum and MIME type; original bytes not compared")},
	{AuditRule: AuditRule{RuleEventVitalRepeated, "review", "A person has more than one primary event of the same vital type", "Compare each event's evidence. Keep genuinely conflicting claims as separate events, record the conflict and supporting evidence; merge import copies of one claim with events merge --dry-run, keeping only a place, date or description that the surviving evidence supports."}, scan: scanRepeatedVitals, class: repeatedVitalClass},
	{AuditRule: AuditRule{RuleFamilyEventLinkRepeated, "structural", "A family links one event as both Family and Primary, with no reference metadata", "Review the two roles. To remove one link, preview with events detach EVENT --from family:FAMILY --role ROLE --dry-run."}, collection: resource.Families, record: checkFamilyEventLinkRepeated, identity: func(details resource.Object) string { return details.Str("event_handle") }},
	{AuditRule: AuditRule{RuleFamilyEventLinkMultiple, "review", "A family links one event more than once, other than a plain Family and Primary pair", "Compare each reference's role, citations, notes, attributes and privacy. Document the evidence for genuinely distinct participations. Otherwise move any evidence to the reference that stays, then preview the removal with events detach EVENT --from family:FAMILY --role ROLE --dry-run."}, collection: resource.Families, record: checkFamilyEventLinkMultiple, identity: func(details resource.Object) string { return details.Str("event_handle") }},
	{AuditRule: AuditRule{RuleEventDuplicate, "review", "Distinct event records repeat a complete claim and participation within one selected profile", "Review complete claims, dates, roles, qualifiers, evidence and all owners; choose an explicit survivor and use events merge --dry-run before accepting any losses or merging confirmed duplicates."}, scan: scanRepeatedEvents, identity: func(details resource.Object) string { return details.Str("participation_hash") }},
}

func AuditRules() []AuditRule {
	rules := []AuditRule{}
	for _, rule := range auditRules {
		rules = append(rules, rule.AuditRule)
	}
	return rules
}

func AuditRuleIDs() []string {
	ids := []string{}
	for _, rule := range auditRules {
		ids = append(ids, string(rule.ID))
	}
	return ids
}

// selectRules returns the registered rules ids name, or every rule without ids.
func selectRules(ids []string) []auditRule {
	if len(ids) == 0 {
		return auditRules
	}
	rules := make([]auditRule, 0, min(len(ids), len(auditRules)))
	for _, rule := range auditRules {
		if slices.Contains(ids, string(rule.ID)) {
			rules = append(rules, rule)
		}
	}
	return rules
}

// checkRuleID fails for IDs no rule registers.
func checkRuleID(id RuleID) error {
	for _, rule := range auditRules {
		if rule.ID == id {
			return nil
		}
	}
	return fault.InvalidInput(fmt.Errorf("unknown audit rule %q; use audit rules", id))
}
