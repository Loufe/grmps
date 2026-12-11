package audit

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func metadataMediaFixture(t *testing.T, d *auditData, handle, date string, attrs []resource.Object) resource.Object {
	t.Helper()
	nativeDate, err := dates.ParseDate(date)
	if err != nil {
		t.Fatal(err)
	}
	media, err := resource.Clone(resource.Object{"handle": handle, "gramps_id": "O" + handle, "desc": "Register image — represented birth 1900", "mime": "image/jpeg", "date": nativeDate, "attribute_list": attrs, "note_list": []string{}})
	if err != nil {
		t.Fatal(err)
	}
	d.add(resource.Media, media, true)
	return media
}

func metadataCompleteAttributes() []resource.Object {
	return []resource.Object{{"type": resource.OriginalFilenameAttribute, "value": "original.jpg"}, {"type": "Provenance", "value": "Family supplied this private original; no public URL."}}
}

func TestAuditMediaMetadataFlagsGapsWithoutInferringDatesOrChangingRecords(t *testing.T) {
	d := newAuditData()
	media := metadataMediaFixture(t, d, "1", "", nil)
	media["path"] = "0123456789abcdef0123456789abcdef.jpg"
	before, _ := resource.Encode(d.records)
	result := auditReport(t, d, "media-metadata-review", "media-title-empty")
	findings := auditFindings(result, "media-metadata-review")
	if len(findings) != 1 || len(auditFindings(result, "media-title-empty")) != 0 {
		t.Fatal("metadata gaps missing or title check duplicated", result)
	}
	missing := resource.HandleValues(findings[0].Obj("details"), "missing")
	if !slices.Equal(missing, []string{"date", "original_filename", "provenance"}) || findings[0].Str("kind") != "review" || findings[0].Obj("details").Str("native_date") != "" || findings[0].Obj("details")["declarations_not_verified"] != true {
		t.Fatal("blank date/storage filename treated as known metadata", findings)
	}
	after, _ := resource.Encode(d.records)
	if string(before) != string(after) || dates.DateText(media.Obj("date")) != "" {
		t.Fatal("audit inferred the dated title or changed original metadata")
	}
}

func TestAuditMediaMetadataPreservesQualifiedUnknownAndRepresentedDates(t *testing.T) {
	for _, date := range []string{"1900", "about 1900", "between 1890 and 1900", "estimated 1900-01", "text:date unknown"} {
		t.Run(date, func(t *testing.T) {
			d := newAuditData()
			media := metadataMediaFixture(t, d, "1", date, metadataCompleteAttributes())
			before, _ := resource.Encode(media.Obj("date"))
			if got := auditReport(t, d, "media-metadata-review"); got.Str("total") != "0" {
				t.Fatal("native precision/qualification was rejected", got)
			}
			after, _ := resource.Encode(media.Obj("date"))
			if string(before) != string(after) {
				t.Fatal("qualified native date changed")
			}
		})
	}
	d := newAuditData()
	attrs := append(metadataCompleteAttributes(), resource.Object{"type": "Represented record date", "value": "1900-01-02"})
	media := metadataMediaFixture(t, d, "copy", "", attrs)
	media["note_list"] = resource.StringArray([]string{"represented"})
	auditSeed(t, d, resource.Notes, `{"handle":"represented","type":"Research","text":{"string":"Represented record date: unknown. The birth date is unknown."}}`)
	result := auditReport(t, d, "media-metadata-review")
	finding := auditFindings(result, "media-metadata-review")[0]
	if !slices.Equal(resource.HandleValues(finding.Obj("details"), "missing"), []string{"date"}) || finding.Obj("details").Str("represented_record_date") != "1900-01-02" {
		t.Fatal("represented date filled the later copy's blank native date", result)
	}
	media["attribute_list"] = append(media["attribute_list"].([]any), map[string]any{"type": "Date qualification", "value": "Date of this later transcript/copy is unknown; represented record date is separate."})
	if got := auditReport(t, d, "media-metadata-review"); got.Str("total") != "0" || dates.DateText(media.Obj("date")) != "" {
		t.Fatal("explicit unknown copy date was rejected or inferred", got)
	}
}

func TestAuditMediaMetadataAcceptsExistingDescriptiveNotesAndTitleUncertainty(t *testing.T) {
	d := newAuditData()
	media := metadataMediaFixture(t, d, "1", "", nil)
	media["desc"] = "Undated photograph of the family"
	media["note_list"] = resource.StringArray([]string{"n"})
	auditSeed(t, d, resource.Notes, `{"handle":"n","gramps_id":"N1","type":"Source text","text":{"string":"Checked relevant original text\nSaved image: old family photograph.jpg\nProvenance: supplied private family original, no public URL.","tags":[]}}`)
	before, _ := resource.Encode(d.get(resource.Notes, "n"))
	if got := auditReport(t, d, "media-metadata-review"); got.Str("total") != "0" || got.Obj("transcription_coverage").Str("declared_checked") != "1" {
		t.Fatal("descriptive metadata required new wording or claimed recertification", got)
	}
	after, _ := resource.Encode(d.get(resource.Notes, "n"))
	if string(before) != string(after) {
		t.Fatal("adequate existing note was changed")
	}
	d.get(resource.Notes, "n").Obj("text")["string"] = "Original filename is unknown. Provenance: supplied photograph; date not shown."
	if got := auditReport(t, d, "media-metadata-review"); got.Str("total") != "0" {
		t.Fatal("explicit unknown filename/date rejected", got)
	}
}

func TestAuditMediaMetadataUsesExactCitationContextButNotSourceDatesOrOtherImages(t *testing.T) {
	d := newAuditData()
	media := metadataMediaFixture(t, d, "1", "", []resource.Object{{"type": resource.OriginalFilenameAttribute, "value": "image.jpg"}})
	auditSeed(t, d, resource.Sources, `{"handle":"s","gramps_id":"S1","title":"Collection","date":{"dateval":[1,1,1900,false]},"media_list":[{"ref":"other"}],"note_list":["unrelated"]}`)
	auditSeed(t, d, resource.Media, `{"handle":"other","gramps_id":"O2","desc":"Other image","attribute_list":[{"type":"Original filename","value":"other.jpg"},{"type":"Provenance","value":"Supplied original"},{"type":"Date qualification","value":"Date unknown"}]}`)
	auditSeed(t, d, resource.Notes, `{"handle":"unrelated","type":"Research","text":{"string":"Saved image: other.jpg\nNo date visible. Supplied original image."}}`)
	auditSeed(t, d, resource.Citations, `{"handle":"c","gramps_id":"C1","source_handle":"s","date":{"dateval":[1,1,1900,false]},"page":"Collection","media_list":[{"ref":"1"}],"note_list":["import"]}`)
	auditSeed(t, d, resource.Notes, `{"handle":"import","gramps_id":"N1","text":{"string":"Source fields:\nRootsMagic TreeShare anID: 123456789:9000:123"}}`)
	result := auditReport(t, d, "media-metadata-review")
	findings := auditFindings(result, "media-metadata-review")
	if len(findings) != 1 || !slices.Equal(resource.HandleValues(findings[0].Obj("details"), "missing"), []string{"date", "provenance"}) {
		t.Fatal("source date/another image/generic import filled metadata", result)
	}
	citation := d.get(resource.Citations, "c")
	citation["page"] = "Archive call number MS/ABC, page 12, entry 8"
	result = auditReport(t, d, "media-metadata-review")
	if !slices.Equal(resource.HandleValues(auditFindings(result, "media-metadata-review")[0].Obj("details"), "missing"), []string{"date"}) {
		t.Fatal("specific archive locator did not record provenance", result)
	}
	d.get(resource.Notes, "import").Obj("text")["string"] = "Checked relevant original text\nNo date is printed on this image."
	if got := auditReport(t, d, "media-metadata-review"); got.Str("total") != "0" || dates.DateText(media.Obj("date")) != "" {
		t.Fatal("exact citation note qualifier rejected or date inferred", got)
	}
}

func TestAuditMediaMetadataScopeExcludesImplicitSourceImagesAndKeepsContextHashes(t *testing.T) {
	d := newAuditData()
	media := metadataMediaFixture(t, d, "1", "1900", []resource.Object{{"type": resource.OriginalFilenameAttribute, "value": "image.jpg"}})
	metadataMediaFixture(t, d, "other", "", nil)
	auditSeed(t, d, resource.Sources, `{"handle":"s","gramps_id":"S1","title":"Collection","media_list":[{"ref":"other"}]}`)
	auditSeed(t, d, resource.Citations, `{"handle":"c","gramps_id":"C1","source_handle":"s","page":"Collection","media_list":[{"ref":"1"}],"note_list":["n"]}`)
	auditSeed(t, d, resource.Notes, `{"handle":"n","gramps_id":"N1","text":{"string":"RootsMagic TreeShare anID: 123456789:9000:123"}}`)
	d.roots[auditKey(resource.Citations, "c")] = true
	if err := d.indexOwners(); err != nil {
		t.Fatal(err)
	}
	options := AuditOptions{Subjects: []string{"citation:C1"}, Rules: []string{"media-metadata-review"}}
	typed, _, err := d.report(options)
	if err != nil {
		t.Fatal(err)
	}
	result, _ := resource.ObjectOf(typed)
	findings := auditFindings(result, "media-metadata-review")
	if len(findings) != 1 || findings[0].Obj("details").Str("title") != media.Str("desc") {
		t.Fatal("implicit source-wide media was selected", result)
	}
	refs := resource.List(findings[0]["records"])
	if len(refs) != 4 || strings.Contains(string(mustEncode(t, refs)), `"handle":"other"`) {
		t.Fatal("exact media/citation/note/source context hashes missing or unrelated image borrowed", findings)
	}

	before := typed.Records[0]
	noteText := d.get(resource.Notes, "n").Obj("text")
	noteText["string"] = noteText.Str("string") + " (corrected)"
	rechecked, _, err := d.report(options)
	if err != nil || len(rechecked.Records) != 1 || rechecked.Records[0].ID != before.ID {
		t.Fatal("editing context should preserve the evidence finding", rechecked, err)
	}
	for i, ref := range before.Records {
		changed := rechecked.Records[0].Records[i].RecordHash != ref.RecordHash
		if changed != (ref.Type == "note" && ref.Handle == "n") {
			t.Fatal("content hash did not track the edited context record", ref, rechecked.Records[0].Records[i])
		}
	}
}

func TestAuditMediaMetadataSourceNotesOnlyDeclareProvenance(t *testing.T) {
	d := newAuditData()
	media := metadataMediaFixture(t, d, "1", "", nil)
	auditSeed(t, d, resource.Sources, `{"handle":"s","title":"Collection","media_list":[{"ref":"1"}],"note_list":["n"]}`)
	auditSeed(t, d, resource.Notes, `{"handle":"n","text":{"string":"Date qualification: unknown\nOriginal filename: register.jpg\nProvenance: supplied original image"}}`)
	if err := d.indexOwners(); err != nil {
		t.Fatal(err)
	}
	before := mustEncode(t, d.records)
	_, details := d.mediaMetadata(media)
	if !slices.Equal(details["missing"].([]string), []string{"date", "original_filename"}) {
		t.Fatal("source note qualified the media date or filename", details)
	}
	if string(before) != string(mustEncode(t, d.records)) {
		t.Fatal("metadata review changed source context")
	}
	auditSeed(t, d, resource.Citations, `{"handle":"c","source_handle":"s","note_list":["n"]}`)
	media["citation_list"] = resource.StringArray([]string{"c"})
	if records, details := d.mediaMetadata(media); records != nil || details != nil {
		t.Fatal("exact citation note did not qualify the media", records, details)
	}
}

func TestAuditMediaMetadataRetainsContextWhenDeclarationsAreAlreadyRecorded(t *testing.T) {
	d := newAuditData()
	media := metadataMediaFixture(t, d, "1", "", metadataCompleteAttributes())
	media["note_list"] = resource.StringArray([]string{"media-note", "missing-note"})
	media["citation_list"] = resource.StringArray([]string{"c", "missing-citation", "c"})
	auditSeed(t, d, resource.Sources, `{"handle":"s","title":"Collection","media_list":[{"ref":"1"}],"note_list":["source-note"]}`)
	auditSeed(t, d, resource.Citations, `{"handle":"c","source_handle":"s","page":"page 12","note_list":["citation-note"]}`)
	for _, handle := range []string{"media-note", "citation-note", "source-note"} {
		d.add(resource.Notes, resource.Object{"handle": handle, "text": resource.Object{"string": "Context without a date qualification"}}, false)
	}
	if err := d.indexOwners(); err != nil {
		t.Fatal(err)
	}
	before := mustEncode(t, d.records)
	records, details := d.mediaMetadata(media)
	if !slices.Equal(details["missing"].([]string), []string{"date"}) {
		t.Fatal("recorded declarations changed", details)
	}
	keys := make([]string, 0, len(records))
	for _, record := range records {
		keys = append(keys, auditKey(record.Type, record.Record.Str("handle")))
	}
	want := []string{"citations/c", "media/1", "notes/citation-note", "notes/media-note", "notes/source-note", "sources/s"}
	if !slices.Equal(keys, want) {
		t.Fatal("review context was skipped, duplicated or reordered", keys)
	}
	if string(before) != string(mustEncode(t, d.records)) {
		t.Fatal("metadata review changed context records")
	}
}

func TestAuditMediaMetadataAcceptsNilMedia(t *testing.T) {
	records, details := newAuditData().mediaMetadata(nil)
	if records == nil || len(records) != 0 || !slices.Equal(details["missing"].([]string), []string{"date", "original_filename", "provenance"}) {
		t.Fatal("missing media changed the review output shape", records, details)
	}
}

// metadataScopeFromPerson expands a person root over remembered records and
// returns the inspected media and the media-metadata scope.
func metadataScopeFromPerson(t *testing.T, person string, records map[resource.Type][]string) (map[string]bool, map[string]bool) {
	t.Helper()
	d, lookup := newAuditData(), resource.NewLookup(nil)
	for kind, bodies := range records {
		for _, body := range bodies {
			var record resource.Object
			if err := jsoninput.Decode([]byte(body), &record); err != nil {
				t.Fatal(err)
			}
			if err := lookup.Remember(kind, record); err != nil {
				t.Fatal(err)
			}
		}
	}
	auditSeed(t, d, resource.People, person)
	d.roots[auditKey(resource.People, "p")] = true
	if err := d.expand(t.Context(), lookup); err != nil {
		t.Fatal(err)
	}
	if err := d.indexOwners(); err != nil {
		t.Fatal(err)
	}
	scope, err := d.metadataMediaScope(false)
	if err != nil {
		t.Fatal(err)
	}
	inspected := map[string]bool{}
	for key := range d.inspect {
		if d.records[key].Type == resource.Media {
			inspected[key] = true
		}
	}
	return inspected, scope
}

func TestAuditMediaMetadataScopeFollowsLDSOrdinanceFamilies(t *testing.T) {
	inspected, scope := metadataScopeFromPerson(t, `{"handle":"p","gramps_id":"I1","lds_ord_list":[{"famc":"f","citation_list":[],"note_list":[]}],"family_list":[],"parent_family_list":[]}`, map[resource.Type][]string{
		resource.Families: {`{"handle":"f","gramps_id":"F1","media_list":[{"ref":"m","citation_list":[],"note_list":[]}]}`},
		resource.Media:    {`{"handle":"m","gramps_id":"O1","desc":"Register image","mime":"image/jpeg"}`},
	})
	if want := map[string]bool{auditKey(resource.Media, "m"): true}; !maps.Equal(inspected, want) || !maps.Equal(scope, want) {
		t.Fatal("LDS ordinance family media inspected without metadata review", inspected, scope)
	}
}

func TestAuditMediaMetadataScopeExcludesMediaReachedOnlyThroughImplicitSourceImages(t *testing.T) {
	inspected, scope := metadataScopeFromPerson(t, `{"handle":"p","gramps_id":"I1","citation_list":["c0"],"family_list":[],"parent_family_list":[]}`, map[resource.Type][]string{
		resource.Citations: {
			`{"handle":"c0","gramps_id":"C0","source_handle":"s","media_list":[]}`,
			`{"handle":"c1","gramps_id":"C1","source_handle":"","media_list":[{"ref":"m2"}]}`,
		},
		resource.Sources: {`{"handle":"s","gramps_id":"S1","media_list":[{"ref":"m1"}]}`},
		resource.Media: {
			`{"handle":"m1","gramps_id":"O1","desc":"Collection image","citation_list":["c1"]}`,
			`{"handle":"m2","gramps_id":"O2","desc":"Image cited from the collection image"}`,
		},
	})
	if len(inspected) != 2 || len(scope) != 0 {
		t.Fatal("media reached only through an implicit source's images selected for metadata review", inspected, scope)
	}
}
