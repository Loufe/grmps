// Package identity parses provider identities and normalizes comparison text.
package identity

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ExternalIdentity names a person in a provider's identity namespace.
// Ancestry retains TreeShare's full key; FamilySearch uses the public Family Tree.
type ExternalIdentity struct {
	Provider string `json:"provider"`
	Tree     string `json:"tree"`
	ID       string `json:"id"`
}

var familySearchID = regexp.MustCompile(`^[A-Z0-9]{4}-[A-Z0-9]{3}$`)

func ParseExternalIdentity(provider, value string) (ExternalIdentity, error) {
	id := ExternalIdentity{Provider: provider, ID: strings.TrimSpace(value)}
	switch provider {
	case "ancestry":
		parts := strings.Split(id.ID, ":")
		if len(parts) != 3 {
			return id, fmt.Errorf("ancestry ID requires the full person:namespace:tree key")
		}
		if tree, err := strconv.ParseUint(parts[2], 10, 64); err == nil && tree != 0 {
			id.Tree = parts[2]
		}
		for _, part := range parts {
			n, err := strconv.ParseUint(part, 10, 64)
			if err != nil || n == 0 {
				return id, fmt.Errorf("invalid Ancestry ID %q", value)
			}
		}
	case "familysearch":
		id.ID = strings.ToUpper(id.ID)
		id.Tree = "family-tree"
		if !familySearchID.MatchString(id.ID) {
			return id, fmt.Errorf("FamilySearch ID requires a Family Tree person ID such as TEST-123")
		}
	default:
		return id, fmt.Errorf("unsupported identity provider %q", provider)
	}
	return id, nil
}

// Canonical parses the ID again and rejects a tree that disagrees with it.
func (id ExternalIdentity) Canonical() (ExternalIdentity, error) {
	canonical, err := ParseExternalIdentity(id.Provider, id.ID)
	if err != nil {
		return canonical, err
	}
	if canonical.Tree != id.Tree {
		return canonical, fmt.Errorf("identity tree does not agree with %s ID", id.Provider)
	}
	return canonical, nil
}

func (id ExternalIdentity) Key() string { return id.Provider + "/" + id.Tree + "/" + id.ID }

func (id ExternalIdentity) AttributeType() string {
	if id.Provider == "ancestry" {
		return "Ancestry ID"
	}
	return "FamilySearch ID"
}
