package resource

import (
	"strings"

	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/output"
)

// PersonLabel names a person summary without its internal handle.
func PersonLabel(person Object) string {
	return strings.TrimSpace(person.Str("gramps_id") + " " + person.Str("name"))
}

// AddressLabel presents the locality fields shared by Gramps addresses and alternate place locations.
func AddressLabel(record Object) string {
	return strings.Join(slicesWithoutEmpty(record.Str("street"), record.Str("locality"), record.Str("parish"),
		record.Str("city"), record.Str("county"), record.Str("state"), record.Str("postal"), record.Str("country")), ", ")
}

// NoteExcerpts presents the shared note excerpt list.
func NoteExcerpts(p *output.Layout, notes Listing[NoteExcerpt], more string) {
	notes.RenderText(p, "Notes", more, []string{"ID", "Type", "Excerpt"}, func(note NoteExcerpt) []string {
		text := note.Text
		if note.Truncated && !strings.HasSuffix(text, "…") {
			text += "…"
		}
		return []string{note.GrampsID, nativecode.TypeName(note.Type), text}
	})
}

func slicesWithoutEmpty(items ...string) []string {
	var present []string
	for _, item := range items {
		if item != "" {
			present = append(present, item)
		}
	}
	return present
}
