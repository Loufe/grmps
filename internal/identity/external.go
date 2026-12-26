// Package identity parses provider identities and normalizes comparison text.
package identity

import (
	"fmt"
	"net/url"
	"strings"
)

// ExternalIdentity names a person in a provider's identity namespace.
// Tree scopes the ID where a site hosts separate trees; a site with one shared
// namespace has a constant tree.
type ExternalIdentity struct {
	Provider string `json:"provider"`
	Tree     string `json:"tree"`
	ID       string `json:"id"`
}

func ParseExternalIdentity(provider, value string) (ExternalIdentity, error) {
	id := ExternalIdentity{Provider: provider, ID: strings.TrimSpace(value)}
	site := siteFor(provider)
	if site == nil {
		return id, fmt.Errorf("unsupported identity provider %q; use %s", provider, strings.Join(providerKeys(), ", "))
	}
	tree, canonical := site.parse(id.ID)
	id.Tree = tree
	if canonical == "" {
		return id, fmt.Errorf("invalid %s %q: expected %s", site.attribute, value, site.format)
	}
	id.ID = canonical
	return id, nil
}

// ParseProfileURL recognizes a link to one person's profile. Links to
// searches, historical records and images name evidence instead of a person.
func ParseProfileURL(raw string) (ExternalIdentity, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || strings.Contains(strings.ToLower(parsed.RawPath), "%2f") {
		return ExternalIdentity{}, false
	}
	for _, site := range sites {
		if value := site.fromURL(parsed); value != "" {
			id, err := ParseExternalIdentity(site.key, value)
			return id, err == nil
		}
	}
	return ExternalIdentity{}, false
}

// ParseExternalReference reads a profile URL or SITE:ID.
func ParseExternalReference(value string) (ExternalIdentity, error) {
	value = strings.TrimSpace(value)
	provider, id, found := strings.Cut(value, ":")
	provider = strings.ToLower(provider)
	if provider == "http" || provider == "https" {
		if profile, ok := ParseProfileURL(value); ok {
			return profile, nil
		}
		return ExternalIdentity{}, fmt.Errorf("%q does not link to a supported person profile; sites are %s", value, strings.Join(providerKeys(), ", "))
	}
	if !found {
		return ExternalIdentity{}, fmt.Errorf("external ID %q must be a profile URL or SITE:ID", value)
	}
	return ParseExternalIdentity(provider, id)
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

// AttributeType names the Gramps person attribute that stores the ID.
func (id ExternalIdentity) AttributeType() string {
	if site := siteFor(id.Provider); site != nil {
		return site.attribute
	}
	return ""
}

// Locator is the citation page text that finds the profile again.
func (id ExternalIdentity) Locator() string {
	if site := siteFor(id.Provider); site != nil {
		return site.locator + " " + id.ID
	}
	return ""
}

// AttributeProvider names the provider whose IDs a Gramps attribute type stores, or returns an empty string.
func AttributeProvider(attribute string) string {
	for _, site := range sites {
		if site.attribute == attribute {
			return site.key
		}
	}
	return ""
}
