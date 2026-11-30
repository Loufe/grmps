package endpoint

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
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

func (r DNAReport) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(r.Person.Str("gramps_id"), r.Person.Str("name"))
	if r.Found != nil {
		if *r.Found {
			p.Document(YDNAResultText(r.Result))
		} else {
			p.Line("No Y-DNA result")
		}
		return p.Err()
	}
	r.renderMatches(p)
	return p.Err()
}

func (r DNAReport) renderMatches(p *output.Layout) {
	resource.ListingOf(r.Matches, r.Total, r.Complete).RenderText(p, "DNA matches", "Run again without --limit to show all matches.",
		[]string{"Association index", "Relationship", "Segments"}, func(match resource.Object) []string {
			return []string{match.Str("person_ref_idx"), match.Str("relation"), strconv.Itoa(len(resource.List(match["segments"])))}
		})
	for _, match := range r.Matches {
		segments := resource.List(match["segments"])
		if len(segments) > 0 {
			p.Section("Segments for association "+match.Str("person_ref_idx"), len(segments), func(p *output.Layout) {
				renderDNASegmentTable(p, segments)
			})
		}
	}
}

type YDNAResultText resource.Object

func (r YDNAResultText) WriteText(w io.Writer) error {
	p := output.NewText(w)
	record := resource.Object(r)
	p.Fields(output.Field("YFull tree version", record.Str("tree_version")))
	lineage := resource.List(record["clade_lineage"])
	p.Section("Haplogroup lineage", len(lineage), func(p *output.Layout) {
		for _, clade := range lineage {
			p.Line(clade.Str("name"))
		}
	})
	return p.Err()
}

func RenderDNASegments(p *output.Layout, segments []resource.Object) {
	p.Section("Segments", len(segments), func(p *output.Layout) {
		renderDNASegmentTable(p, segments)
	})
}

func renderDNASegmentTable(p *output.Layout, segments []resource.Object) {
	rows := make([][]string, 0, len(segments))
	for _, segment := range segments {
		rows = append(rows, []string{segment.Str("chromosome"), segment.Str("start"), segment.Str("stop"), segment.Str("cM"), segment.Str("SNPs"), dnaSide(segment.Str("side"))})
	}
	p.Table([]string{"Chromosome", "Start", "End", "cM", "SNPs", "Side"}, rows)
}

func dnaSide(side string) string {
	switch side {
	case "M":
		return "Maternal"
	case "P":
		return "Paternal"
	default:
		return "Unknown"
	}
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
