package resource

import (
	"context"
	"fmt"
	"net/url"

	"github.com/Loufe/grmps/internal/gramps"
)

// MediaOwner is a record referencing a media record, with clones of its
// media_list entries naming that record and their positions.
type MediaOwner struct {
	Reference
	Record  Object
	Links   []Object
	Indexes []int
}

// MediaOwners scans each incoming record's media_list for entries naming
// handle. The owner records must already be in the lookup.
func (l *Lookup) MediaOwners(ctx context.Context, handle string, refs []Reference) ([]MediaOwner, error) {
	owners := []MediaOwner{}
	for _, ref := range refs {
		record, err := l.BorrowByHandle(ctx, ref.Type, ref.Handle)
		if err != nil {
			return nil, err
		}
		links, _, err := record.ObjectsField("media_list")
		if err != nil {
			return nil, err
		}
		owner := MediaOwner{Reference: ref, Record: record, Links: []Object{}}
		for i, link := range links {
			if link.Str("ref") == handle {
				copy, err := Clone(link)
				if err != nil {
					return nil, err
				}
				owner.Links, owner.Indexes = append(owner.Links, copy), append(owner.Indexes, i)
			}
		}
		owners = append(owners, owner)
	}
	return owners, nil
}

// MissingMediaReport lists media records whose original is missing, each with its issue and, when owners are included, the records that use it.
type MissingMediaReport struct {
	Listing[Object]
	UniquePaths    int  `json:"unique_paths"`
	OwnersIncluded bool `json:"owners_included"`
}

// MissingMediaOwner is a record using a missing media file: where it references the file and its media references.
type MissingMediaOwner struct {
	RecordRef
	Summary         Object   `json:"summary"`
	Locations       []string `json:"locations"`
	MediaReferences []Object `json:"media_references"`
	displayName     string
}

// MissingMedia lists the media records whose original file is missing on the server.
func MissingMedia(ctx context.Context, client *gramps.Client, paging Paging, owners, raw bool) (*MissingMediaReport, error) {
	page, err := ReadPages(ctx, client, "media/", url.Values{"filemissing": {"true"}}, paging)
	if err != nil {
		return nil, fmt.Errorf("native missing-media inspection failed: %w", err)
	}
	lookup := NewLookup(client)
	incoming := map[string][]Reference{}
	if owners {
		// Every page's backlinks and owner records share bounded batches.
		media, refs := []Reference{}, []Reference{}
		for _, record := range page.Records {
			media = append(media, Reference{Media, record.Str("handle")})
		}
		if err := lookup.ReadIncoming(ctx, media, incoming); err != nil {
			return nil, err
		}
		for _, ref := range media {
			refs = append(refs, incoming["media/"+ref.Handle]...)
		}
		if err := lookup.BatchReferences(ctx, refs); err != nil {
			return nil, err
		}
	}
	records := []Object{}
	paths := map[string]bool{}
	for _, record := range page.Records {
		var value Object
		if raw {
			value, err = Clone(record)
			if err != nil {
				return nil, err
			}
		} else {
			value = Media.Summary().Of(record)
		}
		value["checksum"], value["issue"] = record.Str("checksum"), "missing_original"
		if record.Str("path") == "" {
			value["issue"] = "empty_original_path"
		}
		paths[record.Str("path")] = true
		if owners {
			found, err := lookup.MediaOwners(ctx, record.Str("handle"), incoming["media/"+record.Str("handle")])
			if err != nil {
				return nil, err
			}
			// Note hyperlinks remain visible through their locations.
			details := []MissingMediaOwner{}
			for _, owner := range found {
				name := owner.Record.Str("title")
				if owner.Type == People {
					name = NameText(owner.Record.Obj("primary_name"))
				}
				details = append(details, MissingMediaOwner{displayName: name, RecordRef: RecordRef{Type: owner.Type.Name, Handle: owner.Handle, GrampsID: owner.Record.Str("gramps_id")}, Summary: owner.Type.Summary().Of(owner.Record), Locations: ReferenceLocations(owner.Record, Media, record.Str("handle")), MediaReferences: owner.Links})
			}
			value["owners"] = details
		}
		records = append(records, value)
	}
	return &MissingMediaReport{Listing: ListingOf(records, page.Total, page.Complete), UniquePaths: len(paths), OwnersIncluded: owners}, nil
}
