// Package review composes read-only profile summaries, task selection and audits.
package review

import (
	"context"
	"errors"
	"fmt"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

// PeopleOptions selects profiles without expanding one person's audit scope into another's.
type PeopleOptions struct {
	Refs     []string
	Audit    bool
	Summary  bool
	Limit    int
	Accepted *audit.AuditAcceptance
	// NativeDates adds each event's stored Gramps date as date_native.
	NativeDates bool
}

func (o PeopleOptions) Validate() error {
	if len(o.Refs) == 0 {
		return fault.InvalidInput(fmt.Errorf("supply at least one person reference"))
	}
	if !o.Audit && o.Summary {
		return fault.InvalidInput(errors.New("--summary requires --audit=true"))
	}
	if !o.Audit && o.Accepted != nil {
		return fault.InvalidInput(errors.New("--accepted requires --audit=true"))
	}
	subjects := make([]string, len(o.Refs))
	for i, ref := range o.Refs {
		subjects[i] = "person:" + ref
	}
	return (audit.AuditOptions{Subjects: subjects}).Validate()
}

// PeopleResult holds one digest per selected reference, in input order: a listing whose total counts the references, whether each profile's scope was read in full, the transaction it was read at and whether audit findings are included.
type PeopleResult struct {
	resource.Listing[PersonReview]
	ScopeComplete bool   `json:"scope_complete"`
	Transaction   string `json:"transaction"`
	AuditIncluded bool   `json:"audit_included"`
}

func People(ctx context.Context, client *gramps.Client, options PeopleOptions) (PeopleResult, error) {
	if err := options.Validate(); err != nil {
		return PeopleResult{}, err
	}
	auditOptions := audit.AuditOptions{Summary: options.Summary, Accepted: options.Accepted}
	boundary, err := resource.TransactionBoundary(ctx, client)
	if err != nil {
		return PeopleResult{}, err
	}
	refs := options.Refs
	if options.Limit > 0 && len(refs) > options.Limit {
		refs = refs[:options.Limit]
	}
	people := resource.People
	reader := audit.NewReader(client)
	lookup := reader.Lookup()
	records, err := lookup.ResolveRecords(ctx, people, refs)
	if err != nil {
		return PeopleResult{}, err
	}
	if err := warmPersonReviews(ctx, lookup, records); err != nil {
		return PeopleResult{}, err
	}
	tasks, err := resource.ReadUnfinishedTaskHeaders(ctx, client)
	if err != nil {
		return PeopleResult{}, err
	}
	reviews := []PersonReview{}
	cached := map[string]PersonReview{}
	for _, record := range records {
		if review, exists := cached[record.Str("handle")]; exists {
			reviews = append(reviews, review)
			continue
		}
		review, err := personReview(ctx, lookup, record, options.NativeDates)
		if err != nil {
			return PeopleResult{}, err
		}
		openTasks, err := personTasks(ctx, lookup, record, tasks)
		if err != nil {
			return PeopleResult{}, err
		}
		review.Tasks = resource.CompleteListing(openTasks)
		if options.Audit {
			auditOptions.Subjects = []string{"person:handle:" + record.Str("handle")}
			findings, err := reader.Evidence(ctx, auditOptions)
			if err != nil {
				return PeopleResult{}, err
			}
			if findings.Transaction != boundary {
				return PeopleResult{}, resource.BoundaryConflict("profile review", boundary, findings.Transaction)
			}
			review.Findings = &findings
		}
		cached[record.Str("handle")] = review
		reviews = append(reviews, review)
	}
	after, err := resource.TransactionBoundary(ctx, client)
	if err != nil {
		return PeopleResult{}, err
	}
	if boundary != after {
		return PeopleResult{}, resource.BoundaryConflict("profile review", boundary, after)
	}
	total := len(options.Refs)
	return PeopleResult{Listing: resource.ListingOf(reviews, &total, len(reviews) == total), ScopeComplete: true, Transaction: boundary, AuditIncluded: options.Audit}, nil
}
