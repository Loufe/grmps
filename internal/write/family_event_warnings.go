package write

import (
	"slices"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// Warning describes a change in a preview or command receipt.
type Warning struct {
	Code        string             `json:"code"`
	Record      resource.RecordRef `json:"record"`
	EventHandle string             `json:"event_handle"`
	Message     string             `json:"message"`
}

// Warnings derives advisory output from planned or verified diffs.
func Warnings(diffs ...planmodel.RecordDiff) []Warning {
	var warnings []Warning
	for _, diff := range diffs {
		if diff.Type != resource.Families.Singular || diff.Uncertain {
			continue
		}
		for _, change := range diff.Changes {
			if change.Str("field") == "event_ref_list" {
				warnings = appendFamilyEventWarnings(warnings, diff.RecordRef, change)
			}
		}
	}
	return warnings
}

func appendFamilyEventWarnings(warnings []Warning, family resource.RecordRef, change resource.Object) []Warning {
	repeated := resource.RepeatedFamilyEventLinks(resource.Object{"event_ref_list": change["to"]})
	if len(repeated) == 0 {
		return warnings
	}
	prior := resource.RepeatedFamilyEventLinks(resource.Object{"event_ref_list": change["from"]})
	for _, handle := range repeated {
		if _, exists := slices.BinarySearch(prior, handle); !exists {
			warnings = append(warnings, Warning{
				Code: resource.FamilyEventLinkRepeated, Record: family, EventHandle: handle,
				Message: "The same event has both Family and Primary references. Review both roles.",
			})
		}
	}
	return warnings
}

func RenderWarnings(p *output.Layout, warnings []Warning) {
	if len(warnings) > 0 {
		p.Section("Warnings", len(warnings), func(p *output.Layout) {
			for _, warning := range warnings {
				p.Line(warning.Record.String(), "(event "+warning.EventHandle+").", warning.Message)
			}
		})
	}
}
