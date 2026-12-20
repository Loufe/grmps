package resource

import (
	"regexp"
	"strings"
)

var (
	auditCheckedText   = regexp.MustCompile(`(?i)\b(verified (?:source |selected |excerpt |relevant |partial |field )*transcription|(?:visually|manually|independently) (?:re)?(?:checked|inspected)|original[^.\n]{0,60}\b(?:visually |independently |manually )?(?:re)?inspected|(?:re)?checked against (?:the |its )?(?:original|scan|image|visible|rendered))\b`)
	auditCheckedHeader = regexp.MustCompile(`(?i)^(?:checked relevant original text\b|verified text extraction\b[^\n]{0,300}\bchecked in reading order\b)`)
	auditTextDirective = regexp.MustCompile(`(?i)\b(no|not|never|unchecked|unverified|needs?|requires?|next|should|must|attach|create|obtain|please|missing|(?:will|would|may|might|can|could|to)\s+be)\b`)
)

// TranscriptionStatus describes the note's own claim. It cannot establish that
// a reading is accurate or covers the passage used as evidence.
func TranscriptionStatus(note Object) (candidate, declaredChecked bool) {
	text := strings.TrimSpace(note.Obj("text").Str("string"))
	kind := strings.ToLower(note.Str("type"))
	// An acquisition instruction mentioning a future verified transcript is
	// not a declaration that checked text is already present. Restrict the
	// declaration to the note's introductory passage, retaining the full note
	// for the caller's visual review rather than interpreting its genealogy.
	head := []rune(text)
	if len(head) > 400 {
		head = head[:400]
	}
	intro := string(head)
	match := auditCheckedText.FindStringIndex(intro)
	if header := auditCheckedHeader.FindStringIndex(intro); header != nil && (match == nil || header[0] < match[0]) {
		match = header
	}
	declaredChecked = match != nil && !auditTextDirective.MatchString(intro[:match[1]])
	typed := strings.Contains(kind, "transcript") || kind == "source text"
	candidate = text != "" && (typed || declaredChecked && strings.Contains(strings.ToLower(intro), "transcri"))
	return candidate, candidate && declaredChecked
}
