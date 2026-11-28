#!/usr/bin/env python3
"""Pack the Claude Desktop extension from a GoReleaser dist directory.

An MCP Bundle is a ZIP with manifest.json at its root. This script takes the manifest beside it, sets its version from dist/metadata.json, adds the macOS universal and Windows amd64 binaries listed in dist/artifacts.json with the license and notices, writes dist/grmps_v<version>.mcpb and records its SHA-256 in dist/checksums.txt. Entry timestamps come from the binaries, which GoReleaser stamps with the commit time, so rebuilding a commit gives an identical bundle.
"""

import hashlib
import json
from pathlib import Path
import sys
import time
import zipfile

ROOT = Path(__file__).resolve().parent.parent
MANIFEST = Path(__file__).resolve().parent / "mcpb-manifest.json"
# Platform overrides select by OS only, so each OS gets one binary.
BINARIES = {("darwin", "all"): "server/grmps", ("windows", "amd64"): "server/grmps.exe"}
DOCUMENTS = ["LICENSE", "THIRD_PARTY_NOTICES"]


def binaries(dist):
    found = {}
    for artifact in json.loads((dist / "artifacts.json").read_text()):
        platform = (artifact.get("goos"), artifact.get("goarch"))
        if artifact.get("type") == "Binary" and platform in BINARIES:
            if platform in found:
                sys.exit(f"mcpb: more than one {'/'.join(platform)} binary in artifacts.json")
            found[platform] = Path(artifact["path"])
    missing = sorted("/".join(p) for p in BINARIES if p not in found)
    if missing:
        sys.exit(f"mcpb: artifacts.json has no binary for {', '.join(missing)}")
    return {BINARIES[platform]: path for platform, path in found.items()}


def add(bundle, name, data, mode, stamp):
    info = zipfile.ZipInfo(name, date_time=stamp)
    info.create_system = 3  # Unix, so the stored mode keeps the macOS binary executable.
    info.external_attr = (0o100000 | mode) << 16
    info.compress_type = zipfile.ZIP_DEFLATED
    bundle.writestr(info, data)


def main():
    # Artifact paths in artifacts.json are relative to the directory GoReleaser ran in; run from there.
    dist = Path(sys.argv[1] if len(sys.argv) > 1 else "dist")
    version = json.loads((dist / "metadata.json").read_text())["version"]
    manifest = json.loads(MANIFEST.read_text())
    manifest = {**{k: manifest[k] for k in ("manifest_version", "name")}, "version": version, **manifest}
    files = binaries(dist)
    config = manifest["server"]["mcp_config"]
    for platform in manifest["compatibility"]["platforms"]:
        command = config.get("platform_overrides", {}).get(platform, {}).get("command", config["command"])
        if command.removeprefix("${__dirname}/") not in files:
            sys.exit(f"mcpb: the {platform} command {command} names no bundled binary")
    stamp = time.gmtime(files[manifest["server"]["entry_point"]].stat().st_mtime)[:6]

    name = f"grmps_v{version}.mcpb"
    with zipfile.ZipFile(dist / name, "w") as bundle:
        add(bundle, "manifest.json", json.dumps(manifest, indent=2) + "\n", 0o644, stamp)
        for member, path in sorted(files.items()):
            add(bundle, member, path.read_bytes(), 0o755, stamp)
        for document in DOCUMENTS:
            add(bundle, document, (ROOT / document).read_bytes(), 0o644, stamp)

    digest = hashlib.sha256((dist / name).read_bytes()).hexdigest()
    checksums = dist / "checksums.txt"
    lines = [line for line in checksums.read_text().splitlines() if not line.endswith("  " + name)]
    checksums.write_text("\n".join(sorted([*lines, f"{digest}  {name}"], key=lambda line: line.split("  ", 1)[1])) + "\n")
    print(dist / name)


if __name__ == "__main__":
    main()
