package resource

import "encoding/json"

// SourceTextNoteType is Gramps' built-in note type for text taken from a
// source (gen/lib/notetype.py). Note type names match case-sensitively.
const SourceTextNoteType = "Source text"

// NewNote builds a plain-text note.
func NewNote(kind, text string, tags []string) Object {
	if tags == nil {
		tags = []string{}
	}
	return Object{
		"_class":   "Note",
		"type":     kind,
		"text":     map[string]any{"_class": "StyledText", "string": text, "tags": []any{}},
		"tag_list": StringArray(tags),
	}
}

// NoteFormat is the native note format: 1 keeps preformatted layout.
func NoteFormat(preformatted bool) json.Number {
	if preformatted {
		return json.Number("1")
	}
	return json.Number("0")
}

// AppendTextStyles parses styles against the styled text, appends them to its
// tags and validates the result. Without styles, stored tags are untouched.
func AppendTextStyles(styled Object, styles []string) error {
	tags, _, err := styled.ArrayField("tags")
	if err != nil {
		return err
	}
	for _, assignment := range styles {
		style, err := ParseTextStyle(styled.Str("string"), assignment)
		if err != nil {
			return err
		}
		tags = append(tags, map[string]any(style))
	}
	if len(styles) > 0 {
		styled["tags"] = tags
	}
	return ValidateStyledText(styled)
}
