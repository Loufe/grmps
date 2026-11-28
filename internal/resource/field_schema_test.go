package resource

import (
	"errors"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource/schema"
)

func TestWritableDiscoveryMatchesValidationAndReadableExamples(t *testing.T) {
	for _, kind := range Types {
		view, err := schema.Writable(kind.Kind(), "", 1)
		if err != nil {
			t.Fatal(kind.Name, err)
		}
		for _, field := range view.Fields {
			patch := Object{field.Path: example(field)}
			_, err := MutationPatch(kind, patch, nil, nil)
			if field.Writable && err != nil {
				t.Fatalf("%s.%s documented example rejected: %v", kind.Name, field.Path, err)
			}
			if !field.Writable && err == nil {
				t.Fatalf("%s.%s documented restriction not enforced", kind.Name, field.Path)
			}
		}
	}
	for _, tc := range []struct {
		kind Type
		path string
	}{{Events, "date"}, {People, "gender"}, {Citations, "confidence"}} {
		kind := tc.kind
		view, err := schema.Writable(kind.Kind(), tc.path, 1)
		if err != nil {
			t.Fatal(err)
		}
		field := view.Fields[0]
		if _, err := MutationPatch(kind, Object{tc.path: example(field)}, nil, nil); err != nil {
			t.Fatal("readable field example rejected", err)
		}
		for name := range field.ReadableValues {
			if _, err := MutationPatch(kind, nil, nil, []string{tc.path + "=" + name}); err != nil {
				t.Fatal("documented readable value rejected", name, err)
			}
		}
	}
}

func TestWritableDiscoveryNestedClassesAndInheritedRestrictions(t *testing.T) {
	view, err := schema.Writable(Sources.Kind(), "attribute_list[]", 2)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, field := range view.Fields {
		if field.Path == "attribute_list[]._class" {
			found = true
			if field.Constant == nil || *field.Constant != "SrcAttribute" {
				t.Fatal("source attribute class wrong", field)
			}
		}
	}
	if !found {
		t.Fatal("nested attribute fields missing", view)
	}
	view, err = schema.Writable(Families.Kind(), "child_ref_list[]", 3)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range view.Fields {
		if field.Writable || field.Workflow == "" {
			t.Fatal("protected ancestor lost", field)
		}
	}
	for _, path := range []string{"alternate_names.first_name", "primary_name[]", "unknown", "alternate_names[0]"} {
		if _, err := schema.Writable(People.Kind(), path, 2); err == nil {
			t.Fatal("invalid schema path accepted", path)
		}
	}
	var domain *fault.Error
	if _, err := schema.Writable(People.Kind(), "", 0); !errors.As(err, &domain) || domain.Code != fault.InvalidInputCode {
		t.Fatal("unbounded schema depth accepted")
	}
}

func TestSourceAttributeDiscoveryExcludesUnsupportedEvidenceWithoutChangingOtherSchemas(t *testing.T) {
	for _, kind := range []Type{Sources, People, Citations, Events, Sources} {
		view, err := schema.Writable(kind.Kind(), "attribute_list[]", 2)
		if err != nil {
			t.Fatal(err)
		}
		fields := map[string]schema.FieldSchema{}
		for _, field := range view.Fields {
			fields[field.Path] = field
		}
		isSource := kind == Sources || kind == Citations
		for _, path := range []string{"attribute_list[].citation_list", "attribute_list[].note_list"} {
			if _, present := fields[path]; present == isSource {
				t.Fatalf("%s evidence discovery disagrees with native attribute type: %v", kind.Name, fields)
			}
		}
		wantClass := "Attribute"
		if isSource {
			wantClass = "SrcAttribute"
		}
		if constant := fields["attribute_list[]._class"].Constant; constant == nil || *constant != wantClass {
			t.Fatal("native class marker changed", fields)
		}
	}
}

// example is a field's documented example, or nil without one.
func example(field schema.FieldSchema) any {
	if field.FieldExample == nil {
		return nil
	}
	return field.Example
}
