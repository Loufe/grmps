package gedcom

import (
	_ "embed"
	"encoding/json"
)

// Gramps's native event and attribute types for GEDCOM tags, as its own GEDCOM importer maps them.
// The mapping follows Gramps plugins/lib/libgedcom.py.
// Copyright (C) 2000-2007 Donald N. Allingham, 2009-2010 Gary Burton, 2010 Nick Hall,
// 2011 Tim G L Lyons, 2016 Paul R. Culley, 2024 Doug Blank. GPL-2.0-or-later.
// https://github.com/gramps-project/gramps/blob/v6.0.8/gramps/plugins/lib/libgedcom.py

// The embedded tables keep literal protocol tokens separate from their Go consumers.
// Roles describe GEDCOM 7 enumerations; the legacy association tag accepts free text.
//
//go:embed mappings.json
var mappingsJSON []byte

var mappings = readMappings()

type vocabulary struct {
	RecordKinds          map[string]string `json:"record_kinds"`
	EventTypes           map[string]string `json:"event_types"`
	AttributeTypes       map[string]string `json:"attribute_types"`
	Roles                map[string]string `json:"roles"`
	LegacyAssociationTag string            `json:"legacy_association_tag"`
}

func readMappings() vocabulary {
	var value vocabulary
	if err := json.Unmarshal(mappingsJSON, &value); err != nil {
		panic("invalid embedded GEDCOM mappings: " + err.Error())
	}
	return value
}
