package research

import (
	"context"

	"github.com/Loufe/grmps/internal/resource"
)

// RepositoryView is a repository's identity, name, type, URLs and addresses.
type RepositoryView struct {
	Handle    any `json:"handle"`
	GrampsID  any `json:"gramps_id"`
	Name      any `json:"name"`
	Type      any `json:"type"`
	URLs      any `json:"urls"`
	Addresses any `json:"addresses"`
}

func RepositorySummary(record resource.Object) RepositoryView {
	return RepositoryView{Handle: record["handle"], GrampsID: record["gramps_id"], Name: record["name"], Type: record["type"], URLs: record["urls"], Addresses: record["address_list"]}
}

// SourceView is a source's identity and publication details, the repositories holding it and its original URLs.
type SourceView struct {
	Handle       any                  `json:"handle"`
	GrampsID     any                  `json:"gramps_id"`
	Title        any                  `json:"title"`
	Author       any                  `json:"author"`
	Publication  any                  `json:"publication"`
	Abbreviation any                  `json:"abbreviation"`
	Repositories []RepositoryLocation `json:"repositories"`
	// URLs holds original_url, or original_urls when there are several.
	URLs resource.Object `json:",embed"`
}

// RepositoryLocation is where a repository holds a source: the repository, the call number and medium, and the native repository reference.
type RepositoryLocation struct {
	Repository RepositoryView  `json:"repository"`
	CallNumber any             `json:"call_number"`
	Medium     any             `json:"medium"`
	Notes      any             `json:"notes"`
	Reference  resource.Object `json:"reference"`
}

func SourceDetails(ctx context.Context, lookup *Reader, record resource.Object) (*SourceView, error) {
	refs := resource.List(record["reporef_list"])
	if lookup.evidenceLevel() != "repositories" {
		refs = nil
	}
	handles := []string{}
	for _, ref := range refs {
		handles = append(handles, ref.Str("ref"))
	}
	repositories := resource.Repositories
	if err := lookup.Batch(ctx, repositories, handles); err != nil {
		return nil, err
	}
	locations := []RepositoryLocation{}
	for _, ref := range refs {
		repo, err := lookup.ByHandle(ctx, repositories, ref.Str("ref"))
		if err != nil {
			return nil, err
		}
		locations = append(locations, RepositoryLocation{Repository: RepositorySummary(repo), CallNumber: ref["call_number"], Medium: ref["media_type"], Notes: ref["note_list"], Reference: ref})
	}
	urls := resource.Object{}
	resource.AddOriginalURLSummary(urls, record)
	return &SourceView{Handle: record["handle"], GrampsID: record["gramps_id"], Title: record["title"], Author: record["author"], Publication: record["pubinfo"], Abbreviation: record["abbrev"], Repositories: locations, URLs: urls}, nil
}
