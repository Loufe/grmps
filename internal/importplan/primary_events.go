package importplan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
)

// RootsMagic TreeShare exports can leave every IsPrimary flag unset; competing events require a unique native preference or explicit review.
func (p *planner) selectPrimaryEvents() error {
	p.primaryEvents = map[string]map[string]string{}
	for _, record := range p.s.Records {
		match := p.matches[record.Ref]
		if match == nil {
			continue
		}
		if len(match.PrimaryEvents) > 0 && (record.Kind != "person" || match.Action == ActionOmit || match.Boundary) {
			return fmt.Errorf("primary_events requires a selected, retained person: %s", record.Ref)
		}
		for kind := range match.PrimaryEvents {
			if kind != "birth" && kind != "death" {
				return fmt.Errorf("%s: primary_events accepts only birth and death, received %q", record.Ref, kind)
			}
		}
		if record.Kind != "person" || match.Action == ActionOmit || match.Boundary {
			continue
		}
		p.primaryEvents[record.Ref] = map[string]string{}
		for _, kind := range []string{"birth", "death"} {
			candidates, preferred := p.primaryEventCandidates(record.Ref, kind)
			chosen, explicit := match.PrimaryEvents[kind]
			if explicit && !slices.Contains(candidates, chosen) {
				return fmt.Errorf("%s: primary_events.%s must reference a retained %s event owned by this person, received %q", record.Ref, kind, kind, chosen)
			}
			if p.retainedUnset[record.Ref][kind] {
				continue
			}
			// Even a reviewed source preference never replaces an existing Gramps choice; dedicated event commands own that change.
			index := match.Snapshot.Str(kind + "_ref_index")
			if match.Action == ActionExisting && index != "" && index != "-1" {
				continue
			}
			if !explicit {
				switch {
				case len(candidates) == 0:
					continue
				case len(candidates) == 1:
					chosen = candidates[0]
				case len(preferred) == 1:
					chosen = preferred[0]
				default:
					slices.Sort(candidates)
					p.issue("primary_"+kind, record.Ref, fmt.Sprintf("competing %s events %s; set primary_events.%s to a source event reference in this person's mapping, or acknowledge leaving the primary unset", kind, strings.Join(candidates, ", "), kind))
					continue
				}
			}
			p.primaryEvents[record.Ref][kind] = chosen
		}
	}
	return nil
}

func (p *planner) primaryEventCandidates(person, kind string) ([]string, []string) {
	candidates, preferred := []string{}, []string{}
	for _, link := range p.s.Outgoing(person) {
		// A native non-Primary role (a witness) never supplies this person's vital fact.
		if role := link.EventRole(); link.Kind != "event" || p.aliases[link.To] == "" || role != "Primary" {
			continue
		}
		event, err := p.s.Get(link.To)
		if err != nil || event.Kind != "event" || collection.VitalKind(event.Label) != kind || slices.Contains(candidates, event.Ref) {
			continue
		}
		candidates = append(candidates, event.Ref)
		if link.PreferredVital() {
			preferred = append(preferred, event.Ref)
		}
	}
	return candidates, preferred
}
