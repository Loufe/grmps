package endpoint

import (
	"context"
	"errors"
	"net/url"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

// Calculation is a native calculation's subjects, result and options: a span
// names both events, and an estimate names its person.
type Calculation struct {
	Calculation string          `json:"calculation"`
	From        resource.Object `json:"from,omitzero"`
	To          resource.Object `json:"to,omitzero"`
	Person      resource.Object `json:"person,omitzero"`
	Estimate    bool            `json:"estimate,omitempty"`
	Result      resource.Object `json:"result"`
	Options     resource.Object `json:"options"`
	Complete    bool            `json:"complete"`
}

// NativeCalculation retains native estimates and date formatting without
// converting them into recorded birth/death claims.
func NativeCalculation(ctx context.Context, client *gramps.Client, mode string, refs []string, options resource.Object) (Calculation, resource.Object, error) {
	kind := resource.People
	switch mode {
	case "living", "estimated-dates":
	case "span":
		kind = resource.Events
	default:
		return Calculation{}, nil, errors.New("invalid native calculation")
	}
	count := 1
	if mode == "span" {
		count = 2
	}
	if len(refs) != count {
		return Calculation{}, nil, errors.New("incorrect number of calculation subjects")
	}
	query, err := resource.EncodeQueryOptions(options)
	if err != nil {
		return Calculation{}, nil, err
	}
	lookup := resource.NewLookup(client)
	subjects := make([]resource.Object, len(refs))
	for i, ref := range refs {
		subjects[i], err = lookup.Find(ctx, kind, ref)
		if err != nil {
			return Calculation{}, nil, err
		}
	}
	nativePath := "living/" + url.PathEscape(subjects[0].Str("handle"))
	switch mode {
	case "estimated-dates":
		nativePath += "/dates"
	case "span":
		nativePath = "events/" + url.PathEscape(subjects[0].Str("handle")) + "/span/" + url.PathEscape(subjects[1].Str("handle"))
	}
	native, err := resource.ReadJSON[resource.Object](ctx, client, nativePath, query, "native calculation did not return an object")
	if err != nil {
		return Calculation{}, nil, err
	}
	result := Calculation{Calculation: mode, Result: native, Options: options, Complete: true}
	if mode == "span" {
		result.From, result.To = subjects[0], subjects[1]
	} else {
		result.Person, result.Estimate = resource.PersonSummary(subjects[0]), true
	}
	return result, native, nil
}

func ValidateFactsSelection(anchor string, options resource.Object) error {
	if options["handle"] != nil || options["gramps_id"] != nil {
		return errors.New("use --for-person for statistics person references")
	}
	filtered := options.Str("person") != ""
	if filtered != (anchor != "") {
		return errors.New("filtered statistics require both --person-filter FILTER and --for-person ID|HANDLE")
	}
	return nil
}

// FactsReport is the native summary facts with their rank and options and, for
// a filtered selection, its anchor person.
type FactsReport struct {
	Facts    []resource.Object `json:"facts"`
	Count    int               `json:"count"`
	Complete bool              `json:"complete"`
	Rank     any               `json:"rank"`
	Anchor   resource.Object   `json:"anchor,omitzero"`
	Options  resource.Object   `json:"options"`
}

func NativeFacts(ctx context.Context, client *gramps.Client, anchor string, options resource.Object) (FactsReport, []resource.Object, error) {
	if err := ValidateFactsSelection(anchor, options); err != nil {
		return FactsReport{}, nil, err
	}
	options, err := resource.Clone(options)
	if err != nil {
		return FactsReport{}, nil, err
	}
	if options == nil {
		options = resource.Object{}
	}
	var person resource.Object
	if anchor != "" {
		person, err = resource.NewLookup(client).Find(ctx, resource.People, anchor)
		if err != nil {
			return FactsReport{}, nil, err
		}
		options["handle"] = person.Str("handle")
	}
	query, err := resource.EncodeQueryOptions(options)
	if err != nil {
		return FactsReport{}, nil, err
	}
	facts, err := resource.ReadJSON[[]resource.Object](ctx, client, "facts/", query, "native statistics did not return a fact array")
	if err != nil {
		return FactsReport{}, nil, err
	}
	rank := any(1)
	if options["rank"] != nil {
		rank = options["rank"]
	}
	result := FactsReport{Facts: facts, Count: len(facts), Complete: true, Rank: rank, Options: options}
	if person != nil {
		result.Anchor = resource.PersonSummary(person)
	}
	return result, facts, nil
}

func Researcher(ctx context.Context, client *gramps.Client) (resource.Object, error) {
	return resource.ReadJSON[resource.Object](ctx, client, "metadata/researcher/", nil, "native researcher metadata did not return an object")
}

func ValidateResearcherPatch(patch resource.Object) error {
	if len(patch) == 0 {
		return fault.InvalidInput(errors.New("researcher patch requires at least one field"))
	}
	return nil
}
