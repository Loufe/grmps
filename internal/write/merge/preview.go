package merge

import (
	"cmp"
	"context"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strconv"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// MergeRecord is a record besides the candidates that a merge commits, with the paths that reference the removed record and will reference the survivor.
type MergeRecord struct {
	resource.RecordRef
	Paths []string `json:"paths"`
}

func mergeRecords(plan planmodel.MergePlan) []MergeRecord {
	records := []MergeRecord{}
	for _, entry := range plan.Incoming {
		records = append(records, MergeRecord{resource.RefOf(entry.Type, entry.Record), entry.Paths})
	}
	return records
}

// MergeCarried is what the removed record brings to the survivor. Records are its notes, citations, tags and families the survivor lacks, each appended to its field. Lists are its other nonempty lists, whose entries are appended or merged into an equivalent survivor entry. AlternateName is its primary name, or a place's name, which joins the survivor's alternate names unless an equivalent name is there, and Attribute the Merged Gramps ID attribute a person merge appends, whose stored type is that name translated to the server's locale.
type MergeCarried struct {
	Records       []MergeCarriedRecord `json:"records"`
	Lists         []string             `json:"lists"`
	AlternateName string               `json:"alternate_name,omitempty"`
	Attribute     *MergeAttribute      `json:"attribute,omitempty"`
}

func (c MergeCarried) renderText(p *output.Layout, survivor resource.RecordRef) {
	if len(c.Records)+len(c.Lists) == 0 && c.AlternateName == "" && c.Attribute == nil {
		return
	}
	p.Line("Carried to the survivor:")
	p.Indent(func(p *output.Layout) {
		for _, record := range c.Records {
			p.Line(survivor.FieldLabels(record.Field), record.Type, cmp.Or(record.Name, record.GrampsID, record.Handle))
		}
		if len(c.Lists) > 0 {
			lists := make([]string, len(c.Lists))
			for i, list := range c.Lists {
				lists[i] = survivor.FieldLabels(list)
			}
			p.Lines("Lists", lists)
		}
		p.Fields(output.Field("Alternate name", c.AlternateName))
		if c.Attribute != nil {
			p.Fields(output.Field(c.Attribute.Type, c.Attribute.Value))
		}
	})
}

// MergeCarriedRecord is a record the removed record's field references and the survivor's does not; a tag is named by Name.
type MergeCarriedRecord struct {
	resource.RecordRef
	Field string `json:"field"`
	Name  string `json:"name,omitempty"`
}

// MergeAttribute is an attribute's type and value.
type MergeAttribute struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// mergeCarried predicts what the other record brings to the survivor from
// the merge of its Gramps class (pinned Gramps gramps/gen/lib/person.py:596-630
// and 670-691, place.py:320-334 and 616-633, and the others alike, such as
// event.py:424-429), where a handle list adds the entries it lacks
// (notebase.py:185-186). label names a referenced record.
func mergeCarried(plan planmodel.MergePlan, label func(resource.Reference) string) MergeCarried {
	carried := MergeCarried{Records: []MergeCarriedRecord{}, Lists: []string{}}
	for _, field := range Lists[plan.Type] {
		if len(resource.List(plan.Other[field])) == 0 && len(resource.HandleValues(plan.Other, field)) == 0 {
			continue
		}
		t, handles := resource.ReferenceField(field)
		if !handles {
			carried.Lists = append(carried.Lists, field)
			continue
		}
		for _, handle := range resource.HandleValues(plan.Other, field) {
			if slices.Contains(resource.HandleValues(plan.Survivor, field), handle) {
				continue
			}
			entry, ref := MergeCarriedRecord{RecordRef: resource.RecordRef{Type: t.Singular, Handle: handle}, Field: field}, resource.Reference{Type: t, Handle: handle}
			if t == resource.Tags {
				entry.Name = label(ref)
			} else {
				entry.GrampsID = label(ref)
			}
			carried.Records = append(carried.Records, entry)
		}
	}
	switch plan.Type {
	case resource.People:
		if name := plan.Other.Obj("primary_name"); !personHasName(plan.Survivor, name) {
			carried.AlternateName = resource.NameText(name)
		}
		if id := plan.Other.Str("gramps_id"); id != "" {
			carried.Attribute = &MergeAttribute{Type: "Merged Gramps ID", Value: id}
		}
	case resource.Places:
		name := plan.Other.Obj("name")
		if !reflect.DeepEqual(name, plan.Survivor.Obj("name")) && !slices.ContainsFunc(resource.List(plan.Survivor["alt_names"]), func(alt resource.Object) bool { return reflect.DeepEqual(alt, name) }) {
			carried.AlternateName = name.Str("value")
		}
	}
	return carried
}

// personHasName reports whether a person merge leaves name out of person's
// alternate names: its primary name, unless empty, or an alternate name is
// identical or equal to name, agreeing in first name, suffix, title, type,
// call name, nickname, family nickname, date sort value and surnames (pinned Gramps
// gramps/gen/lib/person.py:670-691, name.py:198-212 and 301-320,
// surname.py:90-100 and 123-127, date.py:815-822).
func personHasName(person, name resource.Object) bool {
	names, primary := resource.List(person["alternate_names"]), person.Obj("primary_name")
	text := primary.Str("first_name") + primary.Str("suffix") + primary.Str("title") + primary.Str("nick") + primary.Str("famnick")
	for _, surname := range resource.List(primary["surname_list"]) {
		text += surname.Str("surname") + surname.Str("prefix") + surname.Str("connector")
	}
	if text != "" {
		names = append(names, primary)
	}
	return slices.ContainsFunc(names, func(other resource.Object) bool { return slices.Equal(nameIdentity(other), nameIdentity(name)) })
}

func nameIdentity(name resource.Object) []string {
	identity := []string{}
	for _, key := range []string{"first_name", "suffix", "title", "type", "call", "nick", "famnick"} {
		identity = append(identity, name.Str(key))
	}
	identity = append(identity, cmp.Or(name.Obj("date").Str("sortval"), "0"))
	for _, surname := range resource.List(name["surname_list"]) {
		identity = append(identity, surname.Str("surname"), surname.Str("prefix"), strconv.FormatBool(surname["primary"] == true), surname.Str("origintype"), surname.Str("connector"))
	}
	return identity
}

// mergeChanges lists the survivor's fields that take the other's different
// value (combinedFields) as change entries.
func mergeChanges(plan planmodel.MergePlan) []resource.Object {
	before, after := resource.Object{}, resource.Object{}
	for field, takesOther := range combinedFields(plan.Type, plan.Survivor, plan.Other) {
		if !takesOther {
			continue
		}
		if value, ok := plan.Survivor[field]; ok {
			before[field] = value
		}
		after[field] = plan.Other[field]
	}
	return resource.Changes(before, after)
}

// MergeDiscard is a field whose value the removed record loses: the survivor's kept value and the other's lost value, with the Gramps IDs of the records they name. A conflicting birth or death selection names its event handles.
type MergeDiscard struct {
	Field  string `json:"field"`
	Kept   any    `json:"kept"`
	Lost   any    `json:"lost"`
	KeptID string `json:"kept_id,omitempty"`
	LostID string `json:"lost_id,omitempty"`
}

func mergeDiscards(plan planmodel.MergePlan, label func(resource.Reference) string) []MergeDiscard {
	discards := []MergeDiscard{}
	for _, field := range plan.Discarded {
		discard := MergeDiscard{Field: field, Kept: plan.Survivor[field], Lost: plan.Other[field]}
		t, reference := resource.ReferenceField(field)
		if i := slices.IndexFunc(plan.Vitals, func(vital planmodel.MergeVital) bool { return vital.Field == field }); i >= 0 {
			discard.Kept, discard.Lost, t, reference = plan.Vitals[i].SurvivorHandle, plan.Vitals[i].OtherHandle, resource.Events, true
		}
		if kept, _ := discard.Kept.(string); reference && kept != "" {
			discard.KeptID = label(resource.Reference{Type: t, Handle: kept})
		}
		if lost, _ := discard.Lost.(string); reference && lost != "" {
			discard.LostID = label(resource.Reference{Type: t, Handle: lost})
		}
		discards = append(discards, discard)
	}
	return discards
}

// mergeLabels reads the Gramps IDs, or for tags the names, of the records a
// merge preview names by handle. Missing records are left out. It runs the
// preview builders with a label function that only records what they ask
// for, so the records read are exactly those the preview names.
func mergeLabels(ctx context.Context, client *gramps.Client, plan planmodel.MergePlan) (map[resource.Reference]string, error) {
	byType := map[resource.Type][]string{}
	named := func(ref resource.Reference) string {
		if !slices.Contains(byType[ref.Type], ref.Handle) {
			byType[ref.Type] = append(byType[ref.Type], ref.Handle)
		}
		return ""
	}
	mergeCarried(plan, named)
	mergeDiscards(plan, named)
	labels := map[resource.Reference]string{}
	for _, t := range slices.SortedFunc(maps.Keys(byType), resource.Type.Compare) {
		key := "gramps_id"
		if t == resource.Tags {
			key = "name"
		}
		records, err := resource.StoredBatch(ctx, client, t, byType[t], byType[t], url.Values{"keys": {"handle," + key}})
		if err != nil {
			return nil, err
		}
		for handle, record := range records {
			if label := record.Str(key); label != "" {
				labels[resource.Reference{Type: t, Handle: handle}] = label
			}
		}
	}
	return labels, nil
}
