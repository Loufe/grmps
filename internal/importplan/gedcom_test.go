package importplan

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/collection/gedcom"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func prepareGEDCOM(t *testing.T, text string, people ...string) []planmodel.Operation {
	t.Helper()
	file := filepath.Join(t.TempDir(), "synthetic.ged")
	if err := os.WriteFile(file, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := gedcom.Read(t.Context(), file, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := snapshot.Extract(t.Context(), collection.Selection{People: people, MaxPeople: 10})
	if err != nil || !bundle.Complete || len(bundle.Diagnostics) != 0 {
		t.Fatalf("GEDCOM extraction: %v, diagnostics: %+v", err, bundle.Diagnostics)
	}
	fake := grampsfake.New(t)
	mapping, err := MatchCollection(t.Context(), fake.Client(), bundle, nil, MatchOptions{CreateUnmatched: true})
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := Prepare(t.Context(), fake.Client(), bundle, mapping, PrepareOptions{})
	if err != nil || prepared.ValidateReview(nil) != nil {
		t.Fatalf("GEDCOM preparation: %v, issues: %+v", err, prepared.Issues)
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("preparation wrote to Gramps", request)
		}
	}
	return prepared.Operations
}

func TestPrepareGEDCOMPreservesFactsAndEvidenceOwners(t *testing.T) {
	t.Parallel()
	for _, version := range []string{"5.5.1", "7.0"} {
		t.Run(version, func(t *testing.T) {
			header := "0 HEAD\n1 GEDC\n2 VERS " + version + "\n"
			noteTag, email := "SNOTE", "me@example.org"
			if version == "5.5.1" {
				header += "2 FORM LINEAGE-LINKED\n1 CHAR UTF-8\n"
				noteTag, email = "NOTE", "me@@example.org"
			}
			text := header + fmt.Sprintf(`0 @I1@ INDI
1 NAME John /Example/ Jr.
2 NOTE @@name email %s
2 SOUR @S1@
3 PAGE name page
1 BIRT
2 DATE 1 JAN 1900
2 NOTE @@event email %s
2 SOUR @S1@
3 PAGE birth page
3 %s @N1@
3 DATA
4 TEXT Original birth transcript
5 CONT Second transcript line
1 DEAT
2 DATE ABT 1980
0 @N1@ %s Citation qualification
0 @S1@ SOUR
1 TITL Example register
0 TRLR
`, email, email, noteTag, noteTag)
			operations := prepareGEDCOM(t, text, "person:@I1@")
			creations := labelledGEDCOMCreations(t, operations)
			created := func(kind, label string) planmodel.Operation {
				t.Helper()
				op, ok := creations[kind+":"+label]
				if !ok || op.Ref != "" {
					t.Fatalf("missing %s creation for %q: %+v", kind, label, op)
				}
				return op
			}
			person, birth := created("person", ""), created("event", "Birth")
			nameNote := created("note", "@name email me@example.org")
			eventNote := created("note", "@event email me@example.org")
			citationNote := created("note", "Citation qualification")
			nameCitation, birthCitation := created("citation", "name page"), created("citation", "birth page")
			alias := func(op planmodel.Operation) string { return "$" + op.Key }
			if len(person.Names) != 1 || !person.Names[0].Primary {
				t.Fatalf("primary name missing: %+v", person)
			}
			name := person.Names[0].Input
			if name.Str("first_name") != "John" || name.Str("suffix") != "Jr." || len(resource.List(name["surname_list"])) != 1 || resource.List(name["surname_list"])[0].Str("surname") != "Example" {
				t.Fatalf("NAME payload changed on conversion: %+v", name)
			}
			if !reflect.DeepEqual(name["note_list"], []any{alias(nameNote)}) || !reflect.DeepEqual(name["citation_list"], []any{alias(nameCitation)}) {
				t.Fatalf("name evidence moved or lost: %+v", name)
			}
			for label, want := range map[string]string{"Birth": "1900-01-01", "Death": "about 1980"} {
				if got := dates.DateText(created("event", label).Input["date"].(resource.Object)); got != want {
					t.Errorf("%s date = %q, want %q", label, got, want)
				}
			}
			for _, citation := range []planmodel.Operation{nameCitation, birthCitation} {
				if citation.Input.Str("source_handle") != alias(created("source", "Example register")) {
					t.Errorf("citation source changed: %+v", citation)
				}
			}
			personSubject, birthSubject := "person:"+alias(person), "event:"+alias(birth)
			for _, want := range []struct{ kind, ref, subject, primary string }{
				{"event", alias(birth), personSubject, "birth"},
				{"note", alias(eventNote), birthSubject, ""},
				{"citation", alias(birthCitation), birthSubject, ""},
				{"note", alias(citationNote), "citation:" + alias(birthCitation), ""},
			} {
				if !slices.ContainsFunc(operations, func(op planmodel.Operation) bool {
					if op.Type != want.kind || op.Ref != want.ref {
						return false
					}
					if op.Type != "event" {
						return slices.Contains(op.To, want.subject)
					}
					return slices.ContainsFunc(op.EventLinks, func(link planmodel.EventLinkInput) bool {
						return link.To == want.subject && link.Primary == want.primary
					})
				}) {
					t.Errorf("missing attachment: %+v", want)
				}
			}
			for _, op := range operations {
				if (op.Type == "note" || op.Type == "citation") && slices.Contains(op.To, personSubject) {
					t.Errorf("nested evidence flattened onto person: %+v", op)
				}
			}
		})
	}
}

func TestPrepareGEDCOMConvertsFactsAttributesAndAssociations(t *testing.T) {
	t.Parallel()
	fixture, err := os.ReadFile("testdata/gedcom-facts.ged")
	if err != nil {
		t.Fatal(err)
	}
	operations := prepareGEDCOM(t, string(fixture), "person:@I1@", "person:@I2@")
	creations := map[string]planmodel.Operation{}
	for _, op := range operations {
		if op.Key != "" {
			creations[op.Key] = op
		}
	}
	events := map[string]resource.Object{}
	for _, op := range operations {
		if op.Type == "event" && op.Ref == "" {
			events[op.Input.Str("type")] = op.Input
		}
	}

	person := creations[OperationKey("person:@I1@")]
	assertGEDCOMFactAttributes(t, person, events)
	var citation planmodel.Operation
	for _, op := range creations {
		if op.Type == "citation" {
			citation = op
		}
	}
	confidence, err := resource.EncodeText(citation.Input["confidence"])
	if citation.Key == "" || err != nil || confidence != "4" {
		t.Fatalf("QUAY 3 did not become Very High confidence: %+v (%v)", citation, err)
	}
	if !reflect.DeepEqual(preparedGEDCOMAttribute(person.Input["attribute_list"], "National Origin")["citation_list"], []any{"$" + citation.Key}) {
		t.Error("attribute citation was not attached to the attribute", person.Input["attribute_list"])
	}
	address := resource.List(person.Input["address_list"])
	if len(address) != 1 || address[0].Str("street") != "12 Example Street" || address[0].Str("city") != "Sampletown" {
		t.Error("person address lost", address)
	}
	if len(person.Names) != 2 || resource.List(person.Names[0].Input["surname_list"])[0].Str("prefix") != "van" || resource.List(person.Names[0].Input["surname_list"])[0].Str("surname") != "Example" || person.Names[1].Input.Str("type") != "Also Known As" || person.Names[1].Input.Str("first_name") != "Sandy" {
		t.Errorf("SPFX or ALIA name lost: %+v", person.Names)
	}
	assertGEDCOMAssociations(t, operations)
	for _, op := range operations {
		if op.Type == "note" {
			if note := op.Input["text"].(resource.Object).Str("string"); strings.Contains(note, "folio 7") || strings.Contains(note, "Original date") {
				t.Errorf("redundant evidence note: %q", note)
			}
		}
	}
}

func labelledGEDCOMCreations(t *testing.T, operations []planmodel.Operation) map[string]planmodel.Operation {
	t.Helper()
	creations := map[string]planmodel.Operation{}
	for _, op := range operations {
		if op.Key == "" {
			continue
		}
		label := op.Input.Str("type")
		switch op.Type {
		case "source":
			label = op.Input.Str("title")
		case "citation":
			label = op.Input.Str("page")
		case "note":
			label = op.Input["text"].(resource.Object).Str("string")
		}
		key := op.Type + ":" + label
		if _, duplicate := creations[key]; duplicate {
			t.Fatalf("duplicate creation for %q", key)
		}
		creations[key] = op
	}
	return creations
}

func preparedGEDCOMAttribute(list any, value string) resource.Object {
	for _, item := range resource.List(list) {
		if item.Str("type") == value {
			return item
		}
	}
	return nil
}

func assertGEDCOMFactAttributes(t *testing.T, person planmodel.Operation, events map[string]resource.Object) {
	t.Helper()
	// Empty event types denote person attributes.
	for _, tc := range []struct{ tag, event, attribute, value string }{
		{"CONF", "Confirmation", "Age", "12y"},
		{"CHRA", "Adult Christening", "", ""},
		{"FCOM", "First Communion", "", ""},
		{"ORDN", "Ordination", "", ""},
		{"BARM", "Bar Mitzvah", "", ""},
		{"BASM", "Bas Mitzvah", "", ""},
		{"TITL", "Nobility Title", "", ""},
		{"PROP", "Property", "", ""},
		{"DEAT CAUS", "Death", "Cause", "Fever"},
		{"DEAT ADDR", "Death", "Address", "1 Example Road, Sampletown"},
		{"MARB HUSB AGE", "Marriage Banns", "Father's Age", "25y"},
		{"MARB WIFE AGE", "Marriage Banns", "Mother's Age", "23y"},
		{"MARC", "Marriage Contract", "", ""},
		{"MARL", "Marriage License", "", ""},
		{"MARS", "Marriage Settlement", "", ""},
		{"DIVF", "Divorce Filing", "", ""},
		{"NATI", "", "National Origin", "Examplish"},
		{"DSCR", "", "Description", "Tall"},
		{"IDNO", "", "Identification Number", "12345"},
		{"SSN", "", "Social Security Number", "000-00-0000"},
	} {
		owner := events[tc.event]
		if tc.event == "" {
			owner = person.Input
		}
		if owner == nil {
			t.Errorf("%s did not become a %s event", tc.tag, tc.event)
		} else if tc.attribute != "" && preparedGEDCOMAttribute(owner["attribute_list"], tc.attribute).Str("value") != tc.value {
			t.Errorf("%s did not become a %s attribute %q: %+v", tc.tag, tc.attribute, tc.value, owner["attribute_list"])
		}
	}
	if events["Nobility Title"].Str("description") != "Baron" {
		t.Error("TITL value lost", events["Nobility Title"])
	}
}

func assertGEDCOMAssociations(t *testing.T, operations []planmodel.Operation) {
	t.Helper()
	alias := func(ref string) string { return "$" + OperationKey(ref) }
	associations := map[string]string{}
	for _, op := range operations {
		for _, ref := range op.PersonRefs {
			associations[op.Ref+" "+ref.Str("rel")] = ref.Str("ref")
			if notes, _ := ref["note_list"].([]any); ref.Str("rel") == "Godparent" && len(notes) != 1 {
				t.Error("association note lost", ref)
			}
		}
	}
	for owner, target := range map[string]string{alias("person:@I1@") + " Godparent": alias("person:@I2@"), alias("person:@I1@") + " Alias": alias("person:@I2@"), alias("person:@I2@") + " Godchild": alias("person:@I1@")} {
		if associations[owner] != target {
			t.Errorf("association %s missing: %+v", owner, associations)
		}
	}
	if !slices.ContainsFunc(operations, func(op planmodel.Operation) bool {
		return op.Type == "event" && slices.ContainsFunc(op.EventLinks, func(link planmodel.EventLinkInput) bool {
			return link.Input.Str("role") == "Witness" && link.To == "person:"+alias("person:@I2@")
		})
	}) {
		t.Error("event ASSO did not become a witness role")
	}
}
