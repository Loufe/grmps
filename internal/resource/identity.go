package resource

import (
	"context"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/identity"
)

// IdentityDiagnostic identifies an unsafe native attribute without changing it.
type IdentityDiagnostic struct {
	Handle   string `json:"handle"`
	GrampsID string `json:"gramps_id,omitempty"`
	Provider string `json:"provider"`
	Tree     string `json:"tree,omitempty"`
	ID       string `json:"id"`
	Message  string `json:"message"`
}

// ExternalIdentityProvider names the provider of a native identity attribute, or returns an empty string.
func ExternalIdentityProvider(attr Object) string {
	switch AttributeType(attr) {
	case "Ancestry ID":
		return "ancestry"
	case "FamilySearch ID":
		return "familysearch"
	}
	return ""
}

func (d IdentityDiagnostic) affects(id identity.ExternalIdentity) bool {
	return d.Provider == id.Provider && (d.Tree == "" || d.Tree == id.Tree)
}

func (d IdentityDiagnostic) problem() error {
	return fmt.Errorf("person %s: %s", d.Handle, d.Message)
}

func inspectPersonIdentities(person Object) ([]identity.ExternalIdentity, []IdentityDiagnostic) {
	ids := []identity.ExternalIdentity{}
	diagnostics := []IdentityDiagnostic{}
	seen := map[identity.ExternalIdentity]bool{}
	first := map[string]identity.ExternalIdentity{}
	addProblem := func(id identity.ExternalIdentity, message string) {
		diagnostics = append(diagnostics, IdentityDiagnostic{Handle: person.Str("handle"), GrampsID: person.Str("gramps_id"), Provider: id.Provider, Tree: id.Tree, ID: id.ID, Message: message})
	}
	for _, attr := range List(person["attribute_list"]) {
		provider := ExternalIdentityProvider(attr)
		if provider == "" {
			continue
		}
		id, err := identity.ParseExternalIdentity(provider, attr.Str("value"))
		if err != nil {
			addProblem(id, err.Error())
			continue
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
		scope := id.Provider + "/" + id.Tree
		if old, exists := first[scope]; exists {
			addProblem(id, fmt.Sprintf("conflicting %s attributes: %s and %s", id.AttributeType(), old.ID, id.ID))
		} else {
			first[scope] = id
		}
	}
	return ids, diagnostics
}

// PersonExternalIdentities validates every identity on an explicitly selected
// person, as required for a merge. Tree-wide discovery uses the tolerant index.
func PersonExternalIdentities(person Object) ([]identity.ExternalIdentity, error) {
	ids, diagnostics := inspectPersonIdentities(person)
	if len(diagnostics) > 0 {
		return nil, diagnostics[0].problem()
	}
	return ids, nil
}

// AddPersonExternalIdentity preserves all existing attributes and their evidence.
func AddPersonExternalIdentity(person Object, id identity.ExternalIdentity) error {
	canonical, err := id.Canonical()
	if err != nil {
		return fault.InvalidInput(err)
	}
	existing, diagnostics := inspectPersonIdentities(person)
	for _, problem := range diagnostics {
		if problem.affects(canonical) {
			return problem.problem()
		}
	}
	for _, old := range existing {
		if old.Provider != id.Provider || old.Tree != id.Tree {
			continue
		}
		if old.ID == canonical.ID {
			return nil
		}
		return fmt.Errorf("conflicting %s: existing %s, supplied %s; review before replacing", id.AttributeType(), old.ID, canonical.ID)
	}
	attrs, ok := person["attribute_list"].([]any)
	if person["attribute_list"] != nil && !ok {
		return fmt.Errorf("attribute_list must be a list")
	}
	person["attribute_list"] = append(attrs, map[string]any(NewAttribute(People, id.AttributeType(), canonical.ID)))
	return nil
}

// IdentityIndex keeps every owner and the specific keys requiring repair.
// Diagnostics do not prevent unrelated identities from being resolved.
type IdentityIndex struct {
	owners      map[string][]Object
	blocked     map[string][]IdentityDiagnostic
	indexedKeys map[string][]string // keys to remove when replacing a planned person
	Diagnostics []IdentityDiagnostic
}

func ExternalIdentityIndex(people []Object) *IdentityIndex {
	index := &IdentityIndex{owners: map[string][]Object{}, blocked: map[string][]IdentityDiagnostic{}, Diagnostics: []IdentityDiagnostic{}}
	for _, person := range people {
		index.add(person)
	}
	return index
}

func (index *IdentityIndex) add(person Object) {
	if index.indexedKeys == nil {
		index.indexedKeys = map[string][]string{}
	}
	handle := person.Str("handle")
	index.indexedKeys[handle] = nil
	ids, diagnostics := inspectPersonIdentities(person)
	index.Diagnostics = append(index.Diagnostics, diagnostics...)
	problems := map[string]IdentityDiagnostic{}
	for _, problem := range diagnostics {
		scope := problem.Provider + "/" + problem.Tree
		if _, exists := problems[scope]; !exists {
			problems[scope] = problem
		}
	}
	for _, id := range ids {
		key := id.Key()
		index.indexedKeys[handle] = append(index.indexedKeys[handle], key)
		owners := index.owners[key]
		if !slices.ContainsFunc(owners, func(owner Object) bool { return owner.Str("handle") == handle }) {
			index.owners[key] = append(owners, person)
		}
		for _, scope := range []string{id.Provider + "/" + id.Tree, id.Provider + "/"} {
			if problem, exists := problems[scope]; exists {
				index.blocked[key] = append(index.blocked[key], problem)
			}
		}
	}
}

func ResolveExternalIdentities(index *IdentityIndex, ids []identity.ExternalIdentity) (Object, error) {
	return resolveExternalIdentities(index, ids, "")
}

func resolveExternalIdentities(index *IdentityIndex, ids []identity.ExternalIdentity, checkedPerson string) (Object, error) {
	var found Object
	for _, id := range ids {
		canonical, err := id.Canonical()
		if err != nil {
			return nil, fault.InvalidInput(err)
		}
		if index == nil {
			continue
		}
		for _, problem := range index.blocked[canonical.Key()] {
			if checkedPerson == "" || problem.Handle != checkedPerson {
				return nil, fault.Ambiguous(fmt.Errorf("%s %s requires identity review: %w", canonical.AttributeType(), canonical.ID, problem.problem()))
			}
		}
		owners := index.owners[canonical.Key()]
		if len(owners) > 1 {
			return nil, fault.Ambiguous(fmt.Errorf("%s %s matches multiple Gramps people; resolve duplicate identifiers", canonical.AttributeType(), canonical.ID))
		}
		if len(owners) == 1 {
			if found != nil && found.Str("handle") != owners[0].Str("handle") {
				return nil, fmt.Errorf("external identifiers disagree: they match different Gramps people")
			}
			found = owners[0]
		}
	}
	return found, nil
}

// identityAttributes groups complete native attributes by provider/tree so an
// unrelated attribute edit can preserve an existing problem without approving it.
func identityAttributes(person Object) map[string][]Object {
	groups := map[string][]Object{}
	for _, attr := range List(person["attribute_list"]) {
		provider := ExternalIdentityProvider(attr)
		if provider != "" {
			id, _ := identity.ParseExternalIdentity(provider, attr.Str("value"))
			key := provider + "/" + id.Tree
			groups[key] = append(groups[key], attr)
		}
	}
	return groups
}

func changedIdentityScope(changed map[string]bool, provider, tree string) bool {
	for scope := range changed {
		p, t, _ := strings.Cut(scope, "/")
		if p == provider && (t == "" || tree == "" || t == tree) {
			return true
		}
	}
	return false
}

// CheckPersonExternalIdentities validates only identity namespaces changed by
// this edit, including generic attribute-list replacements and planned creates.
func (l *Lookup) CheckPersonExternalIdentities(ctx context.Context, before, person Object) error {
	old, next := identityAttributes(before), identityAttributes(person)
	changed := map[string]bool{}
	for scope, attrs := range old {
		if !reflect.DeepEqual(attrs, next[scope]) {
			changed[scope] = true
		}
	}
	for scope, attrs := range next {
		if !reflect.DeepEqual(attrs, old[scope]) {
			changed[scope] = true
		}
	}
	ids, diagnostics := inspectPersonIdentities(person)
	for _, problem := range diagnostics {
		if changedIdentityScope(changed, problem.Provider, problem.Tree) {
			return problem.problem()
		}
	}
	selected := []identity.ExternalIdentity{}
	for _, id := range ids {
		if changedIdentityScope(changed, id.Provider, id.Tree) {
			selected = append(selected, id)
		}
	}
	if len(selected) == 0 {
		return nil
	}
	if l.identityOwners == nil {
		people, err := ReadCollection(ctx, l.client, "people/", url.Values{"keys": {"handle,attribute_list"}}, 500)
		if err != nil {
			return err
		}
		l.identityOwners = ExternalIdentityIndex(l.withOverlays(People, people.Records))
	}
	for _, id := range selected {
		// This edit's affected namespaces were freshly validated above. Ignore
		// its old diagnostics so a reviewed repair can replace a broken value.
		owner, err := resolveExternalIdentities(l.identityOwners, []identity.ExternalIdentity{id}, person.Str("handle"))
		if err != nil {
			return err
		}
		if owner != nil && owner.Str("handle") != person.Str("handle") {
			return fmt.Errorf("%s already belongs to person %s", id.AttributeType(), owner.Str("handle"))
		}
	}
	return nil
}

// replace removes the identities indexed for this person, whether read from
// the native collection or an earlier overlay, before indexing its new state.
func (index *IdentityIndex) replace(person Object) {
	handle := person.Str("handle")
	for _, key := range index.indexedKeys[handle] {
		index.owners[key] = slices.DeleteFunc(index.owners[key], func(owner Object) bool { return owner.Str("handle") == handle })
		index.blocked[key] = slices.DeleteFunc(index.blocked[key], func(problem IdentityDiagnostic) bool { return problem.Handle == handle })
	}
	index.Diagnostics = slices.DeleteFunc(index.Diagnostics, func(problem IdentityDiagnostic) bool { return problem.Handle == handle })
	index.add(person)
}
