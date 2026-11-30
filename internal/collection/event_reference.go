package collection

// VitalKind returns a built-in vital type's selection name. Source strings are
// exact: Gramps's XML type map treats lowercase "birth" as a custom type.
func VitalKind(eventType string) string {
	switch eventType {
	case "Birth":
		return "birth"
	case "Death":
		return "death"
	}
	return ""
}

// EventRole reads a reference's exact source role. An unspecified role in a
// caller-built reference retains the native EventRef Primary default.
func (l Link) EventRole() string {
	if l.Event != nil {
		return l.Event.Role
	}
	return "Primary"
}

// PreferredVital belongs to this owner, even when other people share the event.
func (l Link) PreferredVital() bool { return l.Event != nil && l.Event.Preferred }
