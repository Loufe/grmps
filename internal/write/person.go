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

// Mutation returns the validated creation, without contacting the server.
func (o PersonCreate) Mutation() (MutationInput, error) {
	people := resource.People
	patch, err := resource.Clone(o.Input)
	if err != nil {
		return MutationInput{}, err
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
			return MutationInput{}, err
		}
		name["first_name"] = strings.TrimSpace(*o.Given)
	}
	if o.Surname != nil {
		name, err := primaryName()
		if err != nil {
			return MutationInput{}, err
		}
		if err := appendSurname(name, strings.TrimSpace(*o.Surname)); err != nil {
			return MutationInput{}, err
		}
	}
	if o.Gender != nil {
		code, err := resource.GenderCode(*o.Gender)
		if err != nil {
			return MutationInput{}, err
		}
		patch["gender"] = json.Number(strconv.Itoa(code))
	}
	aliases, err := resource.ParsePersonAliases(o.AlternateNames)
	if err != nil {
		return MutationInput{}, err
	}
	names := []any{}
	for _, alias := range aliases {
		names = append(names, map[string]any(resource.NewPersonName(alias.Given, alias.Surname, "Also Known As")))
	}
	if err := appendList(patch, "alternate_names", names); err != nil {
		return MutationInput{}, err
	}
	if err := appendList(patch, "citation_list", resource.StringArray(o.Citations)); err != nil {
		return MutationInput{}, err
	}
	if len(o.NameCitations) > 0 {
		name, err := primaryName()
		if err != nil {
			return MutationInput{}, err
		}
		if err := appendList(name, "citation_list", resource.StringArray(o.NameCitations)); err != nil {
			return MutationInput{}, err
		}
	}
	options := o.MutationInput
	options.Kind, options.Input = people, patch
	_, err = options.Patch()
	return options, err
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

// CreatePerson creates the person, or previews it with DryRun.
func (runtime Runtime) CreatePerson(ctx context.Context, options PersonCreate) (MutationResult, error) {
	mutation, err := options.Mutation()
	if err != nil {
		return MutationResult{}, err
	}
	return runtime.Mutate(ctx, mutation)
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

// Validate checks the edit without contacting the server.
func (o PersonEdit) Validate() error {
	_, err := o.fields()
	return err
}

func (o PersonEdit) fields() (fields personEditFields, err error) {
	defer func() { err = fault.InvalidInput(err) }()
	if o.Generic.HasChanges() {
		generic := o.Generic
		generic.Kind = resource.People
		if _, err := generic.Patch(); err != nil {
			return fields, err
		}
	}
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

// EditPerson applies the edit to the stored person, or previews it with DryRun.
func (runtime Runtime) EditPerson(ctx context.Context, options PersonEdit) (MutationResult, error) {
	fields, err := options.fields()
	if err != nil {
		return MutationResult{}, err
	}
	mutation := options.Generic
	mutation.Kind = resource.People
	inputPatch, err := resource.MutationPatch(mutation.Kind, mutation.Input, nil, nil)
	if err != nil {
		return MutationResult{}, err
	}
	patch, err := resource.MutationPatch(mutation.Kind, nil, nil, mutation.Sets)
	if err != nil {
		return MutationResult{}, err
	}
	return runtime.MutatePrepared(ctx, mutation, func(ctx context.Context, lookup *resource.Lookup, person resource.Object) (resource.Object, error) {
		if err := resource.ResolveReferences(ctx, lookup, inputPatch, resource.Type{}); err != nil {
			return nil, err
		}
		person, err := resource.ApplyPatch(mutation.Kind, person, inputPatch)
		if err != nil {
			return nil, err
		}
		if err := options.editPrimaryName(person); err != nil {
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
		if len(options.NameCitations)+len(options.RemoveNameCitations) > 0 && person.Obj("primary_name") == nil {
			return nil, errors.New("person has no primary name object")
		}
		var adds, removes []string
		for _, item := range []struct {
			path        string
			add, remove []string
		}{
			{"citation_list", options.Citations, options.RemoveCitations},
			{"primary_name.citation_list", options.NameCitations, options.RemoveNameCitations},
		} {
			for _, ref := range item.add {
				adds = append(adds, item.path+"="+ref)
			}
			for _, ref := range item.remove {
				removes = append(removes, item.path+"="+ref)
			}
		}
		if err := resource.ApplyHandleListOperations(ctx, lookup, mutation.Kind, person, adds, removes); err != nil {
			return nil, err
		}
		return PrepareGenericMutation(ctx, lookup, mutation, person, patch)
	})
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
