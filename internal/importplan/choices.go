package importplan

import "fmt"

// MatchChoice contains the fields a reviewer may change on a saved match.
type MatchChoice struct {
	Action           Action            `json:"action"`
	Ref              string            `json:"ref,omitempty"`
	PrimaryEvents    map[string]string `json:"primary_events,omitempty"`
	FamilyChoice     string            `json:"family_choice,omitempty"`
	SupportingChoice string            `json:"supporting_choice,omitempty"`
}

// ApplyChoices overlays choices by source reference, preserving the mapping's
// source and tree binding and its unchanged match data.
func (m *Mapping) ApplyChoices(choices map[string]MatchChoice) error {
	records := make(map[string]*Match, len(m.Records))
	for i := range m.Records {
		records[m.Records[i].Source] = &m.Records[i]
	}
	for source, choice := range choices {
		record := records[source]
		if record == nil {
			return fmt.Errorf("unknown mapping source %s", source)
		}
		if err := record.applyChoice(choice); err != nil {
			return fmt.Errorf("mapping choice for %s: %w", source, err)
		}
	}
	return nil
}

func (m *Match) applyChoice(choice MatchChoice) error {
	if !choice.Action.Valid() || choice.Action == ActionUnresolved {
		return fmt.Errorf("choose existing with ref, create, or omit")
	}
	if (choice.Action == ActionExisting) != (choice.Ref != "") {
		return fmt.Errorf("ref is required for existing and can only be set for existing")
	}
	if choice.Action != m.Action || choice.Ref != m.Ref {
		// These observations describe the former match, whose target can differ.
		m.Snapshot, m.Reused, m.Preserved = nil, false, false
	}
	m.Action, m.Ref = choice.Action, choice.Ref
	m.PrimaryEvents, m.FamilyChoice, m.SupportingChoice = choice.PrimaryEvents, choice.FamilyChoice, choice.SupportingChoice
	return nil
}
