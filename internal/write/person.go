package write

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/identity"
	"github.com/Loufe/grmps/internal/resource"
)

// PersonCreate creates a person from readable name, gender and citation
// fields over the Input patch. Alternate names, citations and the surname are
// appended to the patch's lists, never replacing them.
type PersonCreate struct {
	MutationInput

	Given, Surname, Gender                   *string
	AlternateNames, Citations, NameCitations []string
}

// Prepare validates the creation without contacting the server.
func (o PersonCreate) Prepare() (PreparedMutation, error) {
	people := resource.People
	patch, err := resource.Clone(o.Input)
	if err != nil {
		return PreparedMutation{}, err
	}
	if patch == nil {
		patch = resource.Object{}
	}
	primaryName := func() (resource.Object, error) {
		name, found, err := patch.ObjectField("primary_name")
		if err != nil {
			return nil, err
		}
		if !found || name == nil {
			name = resource.Object{}
			patch["primary_name"] = map[string]any(name)
		}
		return name, nil
	}
	if o.Given != nil {
		name, err := primaryName()
		if err != nil {
			return PreparedMutation{}, err
		}
		name["first_name"] = strings.TrimSpace(*o.Given)
	}
	if o.Surname != nil {
		name, err := primaryName()
		if err != nil {
			return PreparedMutation{}, err
		}
		if err := appendSurname(name, strings.TrimSpace(*o.Surname)); err != nil {
			return PreparedMutation{}, err
		}
	}
	if o.Gender != nil {
		code, err := resource.GenderCode(*o.Gender)
		if err != nil {
			return PreparedMutation{}, err
		}
		patch["gender"] = json.Number(strconv.Itoa(code))
	}
	aliases, err := resource.ParsePersonAliases(o.AlternateNames)
	if err != nil {
		return PreparedMutation{}, err
	}
	names := []any{}
	for _, alias := range aliases {
		names = append(names, map[string]any(resource.NewPersonName(alias.Given, alias.Surname, "Also Known As")))
	}
	if err := appendList(patch, "alternate_names", names); err != nil {
		return PreparedMutation{}, err
	}
	if err := appendList(patch, "citation_list", resource.StringArray(o.Citations)); err != nil {
		return PreparedMutation{}, err
	}
	if len(o.NameCitations) > 0 {
		name, err := primaryName()
		if err != nil {
			return PreparedMutation{}, err
		}
		if err := appendList(name, "citation_list", resource.StringArray(o.NameCitations)); err != nil {
			return PreparedMutation{}, err
		}
	}
	options := o.MutationInput
	options.Kind, options.Input = people, patch
	return options.Prepare()
}

// appendList appends values to record's list at key, creating it when absent.
func appendList(record resource.Object, key string, values []any) error {
	if len(values) == 0 {
		return nil
	}
	items, _, err := record.ArrayField(key)
	if err != nil {
		return err
	}
	record[key] = append(items, values...)
	return nil
}

// appendSurname appends a surname to name's surname list, primary unless the
// list already has a primary surname. An empty surname adds nothing.
func appendSurname(name resource.Object, surname string) error {
	parts, found, err := name.ObjectsField("surname_list")
	if err != nil {
		return err
	}
	if !found {
		name["surname_list"] = []any{}
	}
	if surname == "" {
		return nil
	}
	primary := !slices.ContainsFunc(parts, func(part resource.Object) bool { value, _ := part["primary"].(bool); return value })
	return appendList(name, "surname_list", []any{map[string]any{"_class": "Surname", "surname": surname, "primary": primary}})
}

// PersonEdit changes selected person fields over a generic edit. Names and
// citations are added unless a removal field names them.
type PersonEdit struct {
	Generic                                                                                   MutationInput
	Given, Surname, Gender                                                                    *string
	AncestryID, FamilySearchID                                                                string
	AddAliases, RemoveAliases, Citations, RemoveCitations, NameCitations, RemoveNameCitations []string
}

type personEditFields struct {
	aliases, removed []resource.PersonAlias
	gender           *int
	identities       []identity.ExternalIdentity
}

func (o PersonEdit) fields() (fields personEditFields, err error) {
	if o.Generic.Ref == "" {
		return fields, errors.New("person reference is required")
	}
	if o.Given == nil && o.Surname == nil && o.Gender == nil && o.AncestryID == "" && o.FamilySearchID == "" && len(o.AddAliases)+len(o.RemoveAliases)+len(o.Citations)+len(o.RemoveCitations)+len(o.NameCitations)+len(o.RemoveNameCitations) == 0 && !o.Generic.HasChanges() {
		return fields, errors.New("supply a name, gender, alternate name, citation or external identifier change")
	}
	for _, item := range []struct{ provider, value string }{{"ancestry", o.AncestryID}, {"familysearch", o.FamilySearchID}} {
		if item.value == "" {
			continue
		}
		id, err := identity.ParseExternalIdentity(item.provider, item.value)
		if err != nil {
			return fields, err
		}
		fields.identities = append(fields.identities, id)
	}
	fields.aliases, err = resource.ParsePersonAliases(o.AddAliases)
	if err != nil {
		return fields, err
	}
	fields.removed, err = resource.ParsePersonAliases(o.RemoveAliases)
	if err != nil {
		return fields, err
	}
	for _, alias := range fields.aliases {
		if slices.Contains(fields.removed, alias) {
			return fields, fmt.Errorf("cannot add and remove alternate name %q", alias.String())
		}
	}
	if o.Gender != nil {
		code, err := resource.GenderCode(*o.Gender)
		if err != nil {
			return fields, err
		}
		fields.gender = &code
	}
	return fields, nil
}

// Prepare validates the edit without contacting the server. The input patch
// applies before typed person flags, while assignments apply after them.
func (o PersonEdit) Prepare() (_ func(context.Context, Runtime) (MutationResult, error), err error) {
	defer func() { err = fault.InvalidInput(err) }()
	mutation := o.Generic
	mutation.Kind = resource.People
	input, err := resource.MutationPatch(mutation.Kind, mutation.Input, nil, nil)
	if err != nil {
		return nil, err
	}
	// Person flags edit the stored name structures themselves. Generic fields
	// still receive local validation, as before.
	if len(mutation.Fields) > 0 {
		if _, err := resource.MutationPatch(mutation.Kind, nil, mutation.Fields, nil); err != nil {
			return nil, err
		}
	}
	assignments, err := resource.MutationPatch(mutation.Kind, nil, nil, mutation.Sets)
	if err != nil {
		return nil, err
	}
	prepared, err := mutation.preparePatch(assignments, len(input)+len(mutation.Fields) > 0 || !mutation.HasChanges())
	if err != nil {
		return nil, err
	}
	fields, err := o.fields()
	if err != nil {
		return nil, err
	}
	if o.Given != nil {
		o.Given = new(*o.Given)
	}
	if o.Surname != nil {
		o.Surname = new(*o.Surname)
	}
	citations := o.citationEdits()
	prepare := func(ctx context.Context, lookup *resource.Lookup, person resource.Object) (resource.Object, error) {
		person, err := applyResolvedPatch(ctx, lookup, mutation.Kind, person, input)
		if err != nil {
			return nil, err
		}
		if err := o.editPrimaryName(person); err != nil {
			return nil, err
		}
		for _, id := range fields.identities {
			if err := resource.AddPersonExternalIdentity(person, id); err != nil {
				return nil, err
			}
		}
		if fields.gender != nil {
			person["gender"] = json.Number(strconv.Itoa(*fields.gender))
		}
		if len(fields.aliases)+len(fields.removed) > 0 {
			if err := resource.EditPersonAliases(person, fields.aliases, fields.removed); err != nil {
				return nil, err
			}
		}
		if len(o.NameCitations)+len(o.RemoveNameCitations) > 0 && person.Obj("primary_name") == nil {
			return nil, errors.New("person has no primary name object")
		}
		if err := citations.Apply(ctx, lookup, person); err != nil {
			return nil, err
		}
		return prepared.apply(ctx, lookup, person)
	}
	return func(ctx context.Context, runtime Runtime) (MutationResult, error) {
		return runtime.MutatePrepared(ctx, mutation, prepare)
	}, nil
}

func (o PersonEdit) citationEdits() resource.HandleListOperations {
	var citations resource.HandleListOperations
	for _, item := range []struct {
		path   string
		refs   []string
		remove bool
	}{
		{"citation_list", o.Citations, false},
		{"primary_name.citation_list", o.NameCitations, false},
		{"citation_list", o.RemoveCitations, true},
		{"primary_name.citation_list", o.RemoveNameCitations, true},
	} {
		for _, ref := range item.refs {
			citations.Entries = append(citations.Entries, resource.HandleListOperation{Path: item.path, Target: resource.Citations, Ref: ref, Remove: item.remove})
		}
	}
	return citations
}

// editPrimaryName replaces the given names and the primary surname component.
func (o PersonEdit) editPrimaryName(person resource.Object) error {
	if o.Given == nil && o.Surname == nil {
		return nil
	}
	name, _, err := person.ObjectField("primary_name")
	if err != nil {
		return err
	}
	if name == nil {
		return errors.New("person has no primary_name object")
	}
	if o.Given != nil {
		name["first_name"] = strings.TrimSpace(*o.Given)
	}
	if o.Surname != nil {
		parts, _, err := name.ObjectsField("surname_list")
		if err != nil {
			return err
		}
		if len(parts) == 0 {
			if strings.TrimSpace(*o.Surname) != "" {
				name["surname_list"] = []any{map[string]any{"_class": "Surname", "primary": true, "surname": strings.TrimSpace(*o.Surname)}}
			}
		} else {
			parts[resource.PrimarySurnameIndex(parts)]["surname"] = strings.TrimSpace(*o.Surname)
		}
	}
	if !resource.HasPersonName(name) {
		return errors.New("primary name must retain given names or a surname")
	}
	return nil
}
