#!/usr/bin/env python3
"""Pack the Claude Desktop and Codex desktop bundles from a GoReleaser dist directory."""

import hashlib
import json
from pathlib import Path
import sys
import time
import zipfile

SCRIPTS = Path(__file__).resolve().parent
ROOT = SCRIPTS.parent
# GoReleaser build ID and platform of each bundled binary.
WINDOWS = ("grmps", "windows", "amd64")
MACOS = ("grmps-universal", "darwin", "all")  # Claude's platform overrides select by OS alone.
LAUNCHER = ("grmps-codex", "windows", "amd64")
DOCUMENTS = ["LICENSE", "THIRD_PARTY_NOTICES"]


def read_json(path):
    return json.loads(path.read_text(encoding="utf-8"))


def source_manifest(path):
    manifest = read_json(path)
    if "version" in manifest:
        sys.exit(f"bundles: {path.relative_to(ROOT)} sets version; the release version is added when packing")
    return manifest


def release_binaries(dist):
    found = {}
    for artifact in read_json(dist / "artifacts.json"):
        key = (artifact.get("extra", {}).get("ID"), artifact.get("goos"), artifact.get("goarch"))
        if artifact.get("type") == "Binary" and key in (WINDOWS, MACOS, LAUNCHER):
            if key in found:
                sys.exit(f"bundles: more than one {'/'.join(key)} binary in artifacts.json")
            found[key] = Path(artifact["path"])
    missing = sorted("/".join(key) for key in (WINDOWS, MACOS, LAUNCHER) if key not in found)
    if missing:
        sys.exit(f"bundles: artifacts.json has no binary for {', '.join(missing)}")
    return found


def add(bundle, name, data, mode, stamp):
    info = zipfile.ZipInfo(name, date_time=stamp)
    info.create_system = 3  # Unix, so the stored mode keeps the macOS binary executable.
    info.external_attr = (0o100000 | mode) << 16
    info.compress_type = zipfile.ZIP_DEFLATED
    bundle.writestr(info, data)


def write_bundle(path, manifest_path, manifest, binaries, documents, stamp_source):
    # GoReleaser stamps its binaries with the commit time.
    stamp = time.gmtime(stamp_source.stat().st_mtime)[:6]
    with zipfile.ZipFile(path, "w") as bundle:
        add(bundle, manifest_path, json.dumps(manifest, indent=2) + "\n", 0o644, stamp)
        for member, binary in sorted(binaries.items()):
            add(bundle, member, binary.read_bytes(), 0o755, stamp)
        for member, document in documents.items():
            add(bundle, member, document.read_bytes(), 0o644, stamp)


def pack_claude(dist, version, binaries, documents):
    manifest = source_manifest(SCRIPTS / "mcpb-manifest.json")
    manifest = {**{k: manifest[k] for k in ("manifest_version", "name")}, "version": version, **manifest}
    files = {"server/grmps": binaries[MACOS], "server/grmps.exe": binaries[WINDOWS]}
    config = manifest["server"]["mcp_config"]
    for platform in manifest["compatibility"]["platforms"]:
        command = config.get("platform_overrides", {}).get(platform, {}).get("command", config["command"])
        if command.removeprefix("${__dirname}/") not in files:
            sys.exit(f"bundles: the Claude {platform} command {command} names no bundled binary")
    path = dist / f"grmps_v{version}.mcpb"
    write_bundle(path, "manifest.json", manifest, files, documents, files[manifest["server"]["entry_point"]])
    return path


def pack_codex(dist, version, binaries, documents):
    source = SCRIPTS / "codex"
    manifest_path = ".codex-plugin/plugin.json"
    manifest = {**source_manifest(source / manifest_path), "version": version}
    files = {"bin/grmps.exe": binaries[WINDOWS], "bin/grmps-codex.exe": binaries[LAUNCHER]}
    skills = sorted(path for path in (source / manifest["skills"]).rglob("*") if path.is_file())
    documents = {
        **documents,
        manifest["mcpServers"].removeprefix("./"): source / manifest["mcpServers"],
        **{path.relative_to(source).as_posix(): path for path in skills},
        **{manifest["interface"][key].removeprefix("./"): ROOT / "docs/logo.svg" for key in ("composerIcon", "logo")},
    }
    path = dist / f"grmps_v{version}_codex_windows_amd64.zip"
    write_bundle(path, manifest_path, manifest, files, documents, binaries[WINDOWS])
    return path


def write_checksums(dist, bundles):
    checksums = dist / "checksums.txt"
    lines = {}
    for line in checksums.read_text().splitlines():
        digest, name = line.split("  ", 1)
        lines[name] = digest
    for bundle in bundles:
        lines[bundle.name] = hashlib.sha256(bundle.read_bytes()).hexdigest()
        print(bundle)
    checksums.write_text("".join(f"{digest}  {name}\n" for name, digest in sorted(lines.items())))


def main():
    # Artifact paths in artifacts.json are relative to the directory GoReleaser ran in; run from there.
    dist = Path(sys.argv[1] if len(sys.argv) > 1 else "dist")
    version = read_json(dist / "metadata.json")["version"]
    binaries = release_binaries(dist)
    documents = {name: ROOT / name for name in DOCUMENTS}
    bundles = (pack_claude(dist, version, binaries, documents), pack_codex(dist, version, binaries, documents))
    write_checksums(dist, bundles)


if __name__ == "__main__":
    main()
