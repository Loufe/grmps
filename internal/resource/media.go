package resource

// MediaMetadata owns the edited record and preserves native attribute evidence.
func MediaMetadata(before Object, title, filename, originalURL string, citations []string) (Object, error) {
	after, err := Clone(before)
	if err != nil {
		return nil, err
	}
	after["desc"] = title
	for _, attribute := range [][2]string{{OriginalFilenameAttribute, filename}, {OriginalURLAttribute, originalURL}} {
		if attribute[1] == "" {
			continue
		}
		attr := Object{"_class": "Attribute", "type": attribute[0], "value": attribute[1], "citation_list": []any{}, "note_list": []any{}}
		if err := SetAttribute(after, attr); err != nil {
			return nil, err
		}
	}
	if err := EditHandleList(after, "citation_list", citations, nil); err != nil {
		return nil, err
	}
	return after, nil
}
