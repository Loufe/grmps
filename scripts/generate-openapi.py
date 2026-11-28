#!/usr/bin/env python3
"""Print the embedded OpenAPI document generated from the pinned contract API.

The contract tests pass this script on stdin to python3 in the pinned image
(make schemas rewrites the embedded file). The native app and its unauthenticated
schema route run in-process with disposable databases, caches and configuration;
this script never accepts an external API URL or opens an existing tree.
"""

from contextlib import chdir, redirect_stdout
from importlib import metadata
import json
import os
from pathlib import Path
import secrets
import sys
import tempfile

PINS = {
    "gramps": "6.0.8",
    "gramps-webapi": "3.23.1",
    "gramps-object-query-language": "0.5.4",
}


def schema():
    from gramps.version import VERSION

    versions = {name: metadata.version(name) for name in PINS if name != "gramps"}
    versions["gramps"] = VERSION
    if versions != PINS:
        raise SystemExit(f"OpenAPI generation requires {PINS}; interpreter contains {versions}")

    with tempfile.TemporaryDirectory(prefix="grmps-openapi-") as directory:
        root = Path(directory)
        # Set these before importing the native app or Gramps configuration.
        for key in list(os.environ):
            if key.startswith(("GRAMPS", "CELERY_")) or key in (
                "XDG_CONFIG_HOME", "TMPDIR", "TEMP", "TMP",
            ):
                del os.environ[key]
        for folder in ("db", "media", "tmp", "config/gramps/gramps60"):
            (root / folder).mkdir(parents=True, mode=0o700)
        os.environ.update({
            "XDG_CONFIG_HOME": str(root / "config"),
            "GRAMPSHOME": str(root / "config"),
            "GRAMPS_DATABASE_PATH": str(root / "db"),
            "TMPDIR": str(root / "tmp"),
            "TEMP": str(root / "tmp"),
            "TMP": str(root / "tmp"),
        })
        with chdir(root):
            from gramps_webapi.app import create_app

            app = create_app({
                "TREE": "grmps-openapi",
                "SECRET_KEY": secrets.token_hex(32),
                "USER_DB_URI": f"sqlite:///{root}/users.sqlite",
                "SEARCH_INDEX_DB_URI": f"sqlite:///{root}/index.sqlite",
                "MEDIA_BASE_DIR": str(root / "media"),
                "DISABLE_TELEMETRY": True,
                "REQUEST_CACHE_CONFIG": {"CACHE_TYPE": "NullCache"},
                "THUMBNAIL_CACHE_CONFIG": {"CACHE_TYPE": "NullCache"},
                "PERSISTENT_CACHE_CONFIG": {"CACHE_TYPE": "NullCache"},
                "CELERY_CONFIG": {
                    "task_always_eager": True,
                    "broker_url": "memory://",
                    "result_backend": "cache+memory://",
                },
            }, config_from_env=False)
            response = app.test_client().get("/api/openapi.json")
            if response.status_code != 200:
                raise SystemExit(f"disposable API schema returned HTTP {response.status_code}")
            spec = response.get_json()

    if spec["info"]["version"] != PINS["gramps-webapi"]:
        raise SystemExit("native OpenAPI version does not match the pinned API")
    return normalize(spec)


def normalize(spec):
    # The native validator uses list(VALID_LEAF_OPS), a Python set. Enum order
    # has no schema meaning; normalize only this known nondeterministic array.
    spec["components"]["schemas"]["QueryWhereConditionArgs"]["properties"]["op"]["enum"].sort()
    return spec


def main():
    # Keep native diagnostics out of the generated document.
    with redirect_stdout(sys.stderr):
        spec = schema()
    sys.stdout.buffer.write((json.dumps(spec, ensure_ascii=False, indent=2) + "\n").encode("utf-8"))


if __name__ == "__main__":
    main()
