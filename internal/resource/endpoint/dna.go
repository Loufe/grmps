package endpoint

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

type DNAOptions struct {
	Locale     string
	IncludeRaw bool
	Limit      int
}

func DNAParse(ctx context.Context, client *gramps.Client, text string) ([]resource.Object, error) {
	body, err := resource.Encode(resource.Object{"string": text})
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(ctx, gramps.Request{Method: "POST", Path: "parsers/dna-match", Body: body})
	if err != nil {
		return nil, fmt.Errorf("native DNA parser failed: %w", err)
	}
	return resource.DecodeJSON[[]resource.Object](resp.Body, "native DNA parser did not return a segment array")
}

func (options DNAOptions) Validate(mode string) error {
	_, _, err := options.query(mode)
	return err
}

func (options DNAOptions) query(mode string) (string, url.Values, error) {
	route := map[string]string{"matches": "dna/matches", "ydna": "ydna"}[mode]
	if route == "" {
		return "", nil, errors.New("invalid DNA data mode")
	}
	if mode == "ydna" && options.Limit != 0 {
		return "", nil, errors.New("--limit applies only to DNA matches")
	}
	nativeOptions := resource.Object{"raw": options.IncludeRaw}
	if options.Locale != "" {
		nativeOptions["locale"] = options.Locale
	}
	query, err := resource.EncodeQueryOptions(nativeOptions)
	if err != nil {
		return "", nil, err
	}
	return route, query, nil
}

// DNAReport is a person's native DNA data with the raw and locale choices of
// the request: the matches, at most the limit of them, or the Y-DNA result.
type DNAReport struct {
	Person       resource.Object   `json:"person"`
	RawRequested bool              `json:"raw_requested"`
	Locale       string            `json:"locale"`
	Matches      []resource.Object `json:"matches,omitzero"`
	Count        *int              `json:"count,omitempty"`
	Total        *int              `json:"total,omitempty"`
	Result       resource.Object   `json:"result,omitzero"`
	Found        *bool             `json:"found,omitempty"`
	Complete     bool              `json:"complete"`
}

func DNAData(ctx context.Context, client *gramps.Client, ref, mode string, options DNAOptions) (DNAReport, any, error) {
	route, query, err := options.query(mode)
	if err != nil {
		return DNAReport{}, nil, err
	}
	person, err := resource.NewLookup(client).Find(ctx, resource.People, ref)
	if err != nil {
		return DNAReport{}, nil, err
	}
	resp, err := client.Get(ctx, "people/"+url.PathEscape(person.Str("handle"))+"/"+route, query)
	if err != nil {
		return DNAReport{}, nil, fmt.Errorf("native %s data failed: %w", mode, err)
	}
	result := DNAReport{Person: resource.PersonSummary(person), RawRequested: options.IncludeRaw, Locale: options.Locale}
	if mode != "matches" {
		ydna, err := resource.DecodeJSON[resource.Object](resp.Body, "native Y-DNA data did not return an object")
		if err != nil {
			return DNAReport{}, nil, err
		}
		found := len(ydna) > 0
		result.Result, result.Found, result.Complete = ydna, &found, true
		return result, ydna, nil
	}
	matches, err := resource.DecodeJSON[[]resource.Object](resp.Body, "native DNA matches did not return an array")
	if err != nil {
		return DNAReport{}, nil, err
	}
	refs, _, err := person.ObjectsField("person_ref_list")
	if err != nil {
		return DNAReport{}, nil, err
	}
	for _, match := range matches {
		idx, err := strconv.Atoi(match.Str("person_ref_idx"))
		if err != nil || idx < 0 || idx >= len(refs) || refs[idx].Str("ref") != match.Str("handle") || refs[idx].Str("rel") != "DNA" {
			return DNAReport{}, nil, fault.Conflict(errors.New("native DNA match no longer agrees with its person association; read again"))
		}
	}
	shown, total := matches, len(matches)
	if options.Limit > 0 && len(shown) > options.Limit {
		shown = shown[:options.Limit]
	}
	count := len(shown)
	result.Matches, result.Count, result.Total, result.Complete = shown, &count, &total, count == total
	return result, matches, nil
}
