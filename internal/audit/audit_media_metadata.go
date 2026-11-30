package audit

import (
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/resource"
)

var (
	auditDateUnknown       = regexp.MustCompile(`(?i)\b(?:undated|(?:media|image|scan|photograph|copy|creation|document) (?:date|year)[^.\n]{0,45}(?:unknown|unconfirmed|uncertain|not (?:known|stated|supplied|shown|visible|printed)|unspecified)|(?:date|year) of (?:this|the) (?:media|image|scan|photograph|copy|document)[^.\n]{0,45}(?:unknown|not (?:known|stated|supplied))|no (?:date|year)[^.\n]{0,100}(?:shown|visible|printed|stated))\b`)
	auditDateQualification = regexp.MustCompile(`(?im)^\s*(?:date qualification\s*:\s*\S|(?:date|year)\s*:?\s+(?:unknown|uncertain|unspecified|unconfirmed|not (?:known|stated|supplied|shown|visible|printed))\b|(?:unknown|uncertain|unspecified) (?:date|year)\b)`)
	auditFilenameUnknown   = regexp.MustCompile(`(?i)\b(?:original )?file\s*name[^.\n]{0,25}(?:unknown|not (?:known|supplied|retained)|unspecified)\b`)
	auditFilenameLabel     = regexp.MustCompile(`(?im)^\s*(?:original (?:file|filename|file name)|saved (?:original(?: image| file)?|image)|filename|file name)\s*:\s*([^\n]+)`)
	auditProvenanceLabel   = regexp.MustCompile(`(?im)^\s*(?:provenance|retrieval provenance|origin)\s*:\s*\S`)
	auditSuppliedOriginal  = regexp.MustCompile(`(?i)\b(?:(?:supplied|provided|donated|private)[^.\n]{0,45}(?:original|scan|photograph|screenshot|image|file|copy)|(?:original|scan|photograph|screenshot|image|file|copy)[^.\n]{0,45}(?:supplied|provided|donated))\b`)
	auditSpecificLocator   = regexp.MustCompile(`(?i)\b(page|p\.|folio|fol\.|entry|act|image|reel|sheet|call (?:number|no\.?|#)|shelfmark|archive (?:reference|ref\.?))\s*[:#.]?\s*([\pL\pN][\pL\pN/._-]*)`)
	auditLocatorNumber     = regexp.MustCompile(`[0-9]`)
	auditTitleYear         = regexp.MustCompile(`\b(?:1[0-9]{3}|20[0-9]{2})\b`)
)

// metadataMediaScope excludes media reached only through an implicitly loaded
// source's image list. An explicit source scope deliberately selects its images.
func (d *auditData) metadataMediaScope(all bool) (map[string]bool, error) {
	selected := map[string]bool{}
	if all {
		for snapshot := range d.inspected(resource.Media) {
			selected[auditKey(resource.Media, snapshot.Record.Str("handle"))] = true
		}
		return selected, nil
	}
	pending := slices.Sorted(maps.Keys(d.roots))
	seen := map[string]bool{}
	for len(pending) > 0 {
		key := pending[0]
		pending = pending[1:]
		if seen[key] {
			continue
		}
		seen[key] = true
		snapshot, exists := d.records[key]
		if !exists {
			continue
		}
		if snapshot.Type == resource.Media {
			selected[key] = true
		}
		if snapshot.Type == resource.Sources && d.roots[key] {
			for _, owner := range d.owners[key] {
				if owner.Type == resource.Citations {
					pending = append(pending, auditKey(owner.Type, owner.Handle))
				}
			}
		}
		if err := auditNeighbors(snapshot, func(kind resource.Type, handle string) {
			if kind != resource.Media || snapshot.Type != resource.Sources || d.roots[key] {
				pending = append(pending, auditKey(kind, handle))
			}
		}); err != nil {
			return nil, err
		}
	}
	return selected, nil
}

// mediaMetadata checks declarations and locators without interpreting represented dates; context is retained for review hashes.
func (d *auditData) mediaMetadata(media resource.Object) ([]resource.RecordSnapshot, resource.Object) {
	context := map[string]resource.RecordSnapshot{}
	remember := func(kind resource.Type, record resource.Object) {
		if record != nil {
			context[auditKey(kind, record.Str("handle"))] = resource.RecordSnapshot{Type: kind, Record: record}
		}
	}
	remember(resource.Media, media)
	date := strings.TrimSpace(dates.DateText(media.Obj("date")))
	recorded := mediaMetadataDeclarations{
		date:       date != "" || metadataAttribute(media, resource.DateQualificationAttribute),
		filename:   metadataAttribute(media, resource.OriginalFilenameAttribute),
		provenance: metadataAttribute(media, resource.ProvenanceAttribute) || metadataOriginalURL(media),
	}
	recorded.date = recorded.date || metadataDateQualification(media.Str("desc"))
	recorded.filename = recorded.filename || auditFilenameUnknown.MatchString(media.Str("desc"))
	recorded.provenance = recorded.provenance || auditProvenanceLabel.MatchString(media.Str("desc")) || auditSuppliedOriginal.MatchString(media.Str("desc"))
	checkNotes := func(record resource.Object, qualifyMedia bool) {
		for _, handle := range resource.HandleValues(record, "note_list") {
			note := d.get(resource.Notes, handle)
			remember(resource.Notes, note)
			recorded.includeNote(note.Obj("text").Str("string"), qualifyMedia)
		}
	}
	checkNotes(media, true)
	linked := []resource.Reference{}
	for _, handle := range resource.HandleValues(media, "citation_list") {
		linked = append(linked, resource.Reference{Type: resource.Citations, Handle: handle})
	}
	for _, owner := range d.owners[auditKey(resource.Media, media.Str("handle"))] {
		if owner.Type == resource.Citations || owner.Type == resource.Sources {
			linked = append(linked, owner)
		}
	}
	for _, ref := range linked {
		record := d.get(ref.Type, ref.Handle)
		if record == nil {
			continue
		}
		remember(ref.Type, record)
		recorded.provenance = recorded.provenance || metadataAttribute(record, resource.ProvenanceAttribute) || metadataOriginalURL(record)
		if ref.Type == resource.Citations {
			remember(resource.Sources, d.get(resource.Sources, record.Str("source_handle")))
			// A generic collection title or TreeShare ID is not a locator.
			recorded.provenance = recorded.provenance || !d.genericLocator(record) && metadataSpecificLocator(record.Str("page"))
			checkNotes(record, true)
		} else {
			// Source dates, filenames and notes describing other images cannot qualify this media's own date or original filename.
			recorded.provenance = recorded.provenance || metadataProvenanceText(record.Str("pubinfo")) || metadataSpecificLocator(record.Str("title"))
			checkNotes(record, false)
		}
	}
	missing := []string{}
	if !recorded.date {
		missing = append(missing, "date")
	}
	if !recorded.filename {
		missing = append(missing, "original_filename")
	}
	if !recorded.provenance {
		missing = append(missing, "provenance")
	}
	if len(missing) == 0 {
		return nil, nil
	}
	records := []resource.RecordSnapshot{}
	for _, key := range slices.Sorted(maps.Keys(context)) {
		records = append(records, context[key])
	}
	return records, resource.Object{"missing": missing, "title": media.Str("desc"), "native_date": date, "title_year_hints": auditTitleYear.FindAllString(media.Str("desc"), -1), "represented_record_date": resource.AttributeValue(media, resource.RepresentedRecordDateAttribute), "declarations_not_verified": true, "linked_context_only": true}
}

type mediaMetadataDeclarations struct {
	date       bool
	filename   bool
	provenance bool
}

func (d *mediaMetadataDeclarations) includeNote(text string, qualifyMedia bool) {
	if qualifyMedia {
		d.date = d.date || metadataDateQualification(text)
		d.filename = d.filename || auditFilenameUnknown.MatchString(text)
		for _, match := range auditFilenameLabel.FindAllStringSubmatch(text, -1) {
			d.filename = d.filename || strings.TrimSpace(match[1]) != ""
		}
	}
	d.provenance = d.provenance || metadataProvenanceText(text)
}

func metadataAttribute(record resource.Object, name string) bool {
	for _, attr := range resource.List(record["attribute_list"]) {
		if strings.EqualFold(strings.Join(strings.Fields(resource.AttributeType(attr)), " "), name) && strings.TrimSpace(attr.Str("value")) != "" {
			return true
		}
	}
	return false
}

func metadataDateQualification(text string) bool {
	return auditDateUnknown.MatchString(text) || auditDateQualification.MatchString(text)
}

func metadataOriginalURL(record resource.Object) bool {
	for _, raw := range resource.OriginalURLs(record) {
		if metadataSpecificURL(raw) {
			return true
		}
	}
	return false
}

func metadataSpecificURL(raw string) bool {
	if resource.ValidateOriginalURL(raw) != nil {
		return false
	}
	parsed, _ := url.Parse(raw)
	path := strings.Trim(parsed.Path, "/")
	return (path != "" || parsed.RawQuery != "") && !strings.Contains(strings.ToLower(path), "search/collections")
}

func metadataSpecificLocator(text string) bool {
	if auditGenericLocator.MatchString(strings.TrimSpace(text)) {
		return false
	}
	for _, match := range auditSpecificLocator.FindAllStringSubmatch(text, -1) {
		value := strings.ToLower(match[2])
		if slices.Contains([]string{"unknown", "unspecified", "not", "missing", "none", "unavailable", "collection"}, value) {
			continue
		}
		kind := strings.ToLower(match[1])
		if auditLocatorNumber.MatchString(match[2]) || strings.HasPrefix(kind, "call ") || kind == "shelfmark" || strings.HasPrefix(kind, "archive ") {
			return true
		}
	}
	return false
}

func metadataProvenanceText(text string) bool {
	if auditProvenanceLabel.MatchString(text) || auditSuppliedOriginal.MatchString(text) || metadataSpecificLocator(text) {
		return true
	}
	for _, raw := range auditHTTPURL.FindAllString(text, -1) {
		if metadataSpecificURL(strings.TrimRight(raw, ".,;)]}")) {
			return true
		}
	}
	return false
}
