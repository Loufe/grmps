#!/usr/bin/env python3
"""Print offline discovery generated from the pinned native query registries.

The contract tests pass this script on stdin to python3 in the pinned image
(make schemas rewrites the embedded file). It imports static model metadata
only and never opens a database, authenticates or makes a server request.
"""

import json
import sys
from importlib import metadata

from gramps.version import VERSION
from gramps_object_query_language import query, query_lang

PINS = {
    "gramps": "6.0.8",
    "gramps-webapi": "3.23.1",
    "gramps-object-query-language": "0.5.4",
}


def model():
    versions = {name: metadata.version(name) for name in PINS if name != "gramps"}
    versions["gramps"] = VERSION
    if versions != PINS:
        raise SystemExit(f"query model requires {PINS}; interpreter contains {versions}")
    records = {}
    for name in (
        "PERSON", "FAMILY", "EVENT", "PLACE", "SOURCE", "CITATION",
        "REPOSITORY", "NOTE", "MEDIA", "TAG",
    ):
        spec = getattr(query, name)
        secondary = {field: kind for field, kind, _ in spec.cls.get_secondary_fields()}
        columns = []
        for column in sorted(spec.columns):
            # The extra native columns (given_name/surname/enclosed_by) are
            # registered text columns, not fields inferred from writable JSON.
            kind = secondary.get(column)
            if kind is None:
                if column not in spec.text_columns:
                    raise SystemExit(f"untyped native column {spec.table}.{column}")
                kind = "string"
            columns.append({
                "name": column,
                "type": kind,
                "locale_sort": column in spec.text_columns,
            })
        relationships = [
            {"name": name, "target": target.table}
            for name, (target, _) in sorted(
                query._RELATIONSHIPS.get(spec.table, {}).items()
            )
        ]
        collections = []
        for name, collection in sorted(query._COLLECTIONS.get(spec.table, {}).items()):
            entry = {"name": name, "select": f"count({name})"}
            if isinstance(collection, query.Backlinks):
                entry.update({"condition_scope": "backlinks", "target": None})
            else:
                entry.update({
                    "target": collection.target.table,
                    "condition_scope": "record",
                })
                if collection.self_link_field:
                    # child_refs conditions address the reciprocal ChildRef,
                    # rather than the target Family's own fields.
                    schema = query.walk_schema(
                        collection.target, (collection.self_link_field, 0)
                    )
                    entry.update({
                        "condition_scope": "reference",
                        "condition_fields": sorted(query._schema_properties(schema)),
                        "self_link_field": collection.self_link_field,
                    })
            collections.append(entry)
        records[spec.table] = {
            "columns": columns,
            "relationships": relationships,
            "collections": collections,
        }
    return {
        "api_version": PINS["gramps-webapi"],
        "gramps_version": PINS["gramps"],
        "query_model_version": PINS["gramps-object-query-language"],
        "operators": sorted(query_lang.VALID_LEAF_OPS),
        "records": records,
    }


def main():
    sys.stdout.write(json.dumps(model(), sort_keys=True, indent=2) + "\n")


if __name__ == "__main__":
    main()
