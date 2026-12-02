#!/usr/bin/env bash
# Verifies a make dist directory on Linux amd64: checksums, the packaged command and both desktop bundles.
# Usage: check-dist.sh DIST [TAG]; TAG defaults to the version GoReleaser recorded.
set -euxo pipefail

dist=$1
tag=${2:-v$(jq -er .version "$dist/metadata.json")}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

cd "$dist"
sha256sum --check --strict checksums.txt
tar -xzf "grmps_${tag}_linux_amd64.tar.gz" -C "$work"
test "$("$work/grmps/grmps" --version)" = "grmps version $tag"
"$work/grmps/grmps" audit rules

unzip -q "grmps_${tag}.mcpb" -d "$work/mcpb"
test "$(jq -r .version "$work/mcpb/manifest.json")" = "${tag#v}"
test -x "$work/mcpb/server/grmps"
test -f "$work/mcpb/server/grmps.exe"

codex_bundle="$work/codex-bundle"
unzip -q "grmps_${tag}_codex_windows_amd64.zip" -d "$codex_bundle"
manifest="$codex_bundle/.codex-plugin/plugin.json"
jq -e 'all(.author.name, (.interface | .displayName, .shortDescription, .longDescription, .developerName, .category); type == "string" and test("\\S")) and (.interface.capabilities | type == "array")' "$manifest" > /dev/null
test "$(jq -r .version "$manifest")" = "${tag#v}"
test -f "$codex_bundle/$(jq -r .mcpServers "$manifest")"
test -f "$codex_bundle/$(jq -r .onboardingSkill "$manifest")"
test -s "$codex_bundle/$(jq -er .interface.composerIcon "$manifest")"
test -s "$codex_bundle/$(jq -er .interface.logo "$manifest")"
test -s "$codex_bundle/bin/grmps-codex.exe"
unzip -p "grmps_${tag}_windows_amd64.zip" grmps/grmps.exe | cmp "$codex_bundle/bin/grmps.exe" -
