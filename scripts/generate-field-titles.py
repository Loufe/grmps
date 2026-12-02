#!/usr/bin/env python3
"""Print the English titles the pinned Gramps gives its object fields.

The contract tests pass this script on stdin to python3 in the pinned image
(make schemas rewrites the embedded file). It reads get_schema() of the primary
objects and every object nested in them, keyed by native class, with the class
of a nested object or list item. Titles are the untranslated msgids.
"""

import json
import sys

from gramps.gen.const import GRAMPS_LOCALE
from gramps.version import VERSION

PIN = "6.0.8"


def untranslated(msgid, context=""):
    return msgid


def titles():
    if VERSION != PIN:
        raise SystemExit(f"field titles require Gramps {PIN}; interpreter contains {VERSION}")
    # gramps.gen.lib binds these at import, so replace them first to keep the
    # English msgids whatever the interpreter's locale.
    GRAMPS_LOCALE.translation.gettext = untranslated
    GRAMPS_LOCALE.translation.sgettext = untranslated
    from gramps.gen import lib

    classes = {}

    def visit(schema):
        name = schema["properties"]["_class"]["enum"][0]
        fields = {}
        for field, prop in schema["properties"].items():
            nested = prop.get("items", prop)
            entry = {}
            if "title" in prop:
                entry["title"] = prop["title"]
            if "_class" in nested.get("properties", {}):
                entry["class"] = visit(nested)
            if entry:
                fields[field] = entry
        if classes.setdefault(name, fields) != fields:
            raise SystemExit(f"{name} has different schemas in different objects")
        return name

    for name in (
        "Person", "Family", "Event", "Place", "Source", "Citation",
        "Repository", "Note", "Media", "Tag",
    ):
        visit(getattr(lib, name).get_schema())
    # Gramps titles both child relationships "Type"; its child reference editor
    # (gui/glade/editchildref.glade) names them by parent, as a field list must.
    classes["ChildRef"]["frel"]["title"] = "Relationship to Father"
    classes["ChildRef"]["mrel"]["title"] = "Relationship to Mother"
    return {"gramps_version": VERSION, "classes": classes}


def main():
    sys.stdout.write(json.dumps(titles(), sort_keys=True, indent=2) + "\n")


if __name__ == "__main__":
    main()
