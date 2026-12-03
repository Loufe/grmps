package importplan

import (
	"encoding/json"
	"fmt"
	"slices"
)

// groupRepeatedCitations shares one citation among source citations that
// repeat it exactly: the same mapping choice, source, page, text, fields,
// date, privacy, files and links, differing only in native IDs and in the
// facts that cite them. RootsMagic TreeShare stores one copy of an Ancestry
// citation per fact it supports. Sharing loses nothing, so it needs no review;
// a reviewed document group takes precedence.
func (p *planner) groupRepeatedCitations(records []Match) error {
	first := map[string]string{}
	for _, match := range records {
		if match.Kind != "citation" || match.Action != ActionCreate && match.Action != ActionExisting || p.citationAliases[match.Source] != "" {
			continue
		}
		if p.options.Evidence != nil {
			if _, reviewed := p.options.Evidence.Citations[match.Source]; reviewed {
				continue
			}
		}
		key, err := p.repeatedCitationKey(match)
		if err != nil {
			return err
		}
		if owner := first[key]; owner != "" {
			p.citationAliases[match.Source] = owner
		} else {
			first[key] = match.Source
		}
	}
	return nil
}

func (p *planner) repeatedCitationKey(match Match) (string, error) {
	record, err := p.s.Get(match.Source)
	if err != nil {
		return "", err
	}
	links := []string{}
	for _, link := range p.s.Outgoing(record.Ref) {
		target := any(link.To)
		// URLs and notes are copied with each citation; compare their content.
		if owned, err := p.s.Get(link.To); err == nil && (owned.Kind == "url" || owned.Kind == "note") {
			target = []any{owned.Kind, owned.Label, comparisonRow(owned.Raw), owned.Fields, typedContent(*owned)}
		}
		metadata := linkMetadata(link)
		delete(metadata, "SortOrder")
		data, err := json.Marshal([]any{link.Kind, target, metadata})
		if err != nil {
			return "", fmt.Errorf("compare citation %s: %w", record.Ref, err)
		}
		links = append(links, string(data))
	}
	slices.Sort(links)
	return fingerprintHash(record.Ref, []any{match.Action, match.Ref, record.Label, comparisonRow(record.Raw), record.Fields, record.Date, typedContent(*record), record.Evidence, links})
}
