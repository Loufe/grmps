# Maintaining

Procedures for maintainers: the native API contract suites, schema regeneration, API upgrades and releases. When to run the contract suites is a rule in [AGENTS.md](../AGENTS.md#tests); this document covers how they work.

## Native API contract tests

```sh
make test-contract
make test-contract-queued
```

The contract suite runs the pinned Gramps Web API image (`serverImage` in `internal/contract/server_test.go`) with a local Docker daemon, or rootless Podman through its Docker-compatible `docker` command, and skips when neither is available. The first run pulls the image, about 2 GB. Each test starts its own disposable container on a loopback port, so databases, credentials and media stay inside it; the suite accepts no external server URL.

Both contract targets default to two parallel tests. Override the test concurrency with `make test-contract CONTRACT_PARALLEL=4` or `make test-contract-queued CONTRACT_PARALLEL=4`; a test may own more than one container.

The queued profile exercises real pending Celery jobs, CLI process interruption and recovery. Its container keeps a filesystem broker and SQLite result database under the container's `/tmp`, and jobs stay pending until a test starts a Celery worker in the same container. It needs no external queue service.

On pushes to `main` and on pull requests, GitHub Actions runs the repository checks (`make check-repo`) on Linux and runs the tests, vulnerability scan, build and CLI smoke checks on Linux, macOS and Windows. Routine runs use the race detector on Linux. The draft release workflow enables it on all three platforms before building archives.

Both contract profiles share one Ubuntu 24.04 job. It skips Docker when all changes are to `README.md`, `CONTRIBUTING.md` or Markdown under `docs/`. Release tags and runs without a verifiable base commit always run both profiles. No production tree or saved login is used.

## Schemas

The embedded OpenAPI document and offline query catalog in `internal/resource/schema` come from `scripts/generate-openapi.py` and `scripts/generate-query-model.py`, run inside the pinned image. The contract suite checks that both match; `make schemas` rewrites them. The query generator reads the native query registries of Gramps 6.0.8 and `gramps-object-query-language` 0.5.12, never a database or writable-field schema. The OpenAPI generator requests the schema from an in-process disposable API with private temporary configuration and databases and accepts no server URL; its output preserves upstream object order. Every disposable server's schema is also compared with the embedded document, and native contracts exercise the advertised columns, hops and collection counts and the GOQL comparisons.

## API upgrade

1. Change `schema.OpenAPIVersion` (and `schema.GrampsVersion` for a new native release), the contract image pin and the generator pins together.
2. Run `make schemas`, then both contract suites.
3. Classify every pinned operation in `endpoint.APICoverage`; a unit test fails on unclassified or removed operations.
4. Keep `schema.NativeFieldDifferences` matching native readback, which `TestNativeAPICoverageContract` checks.
5. Imports and reconciliation must retain the guarantees documented in [the design](design.md).

## Performance measurements

Measure snapshot pagination against a disposable native server with `GRMPS_PERFORMANCE=1 make test-contract` (or select `TestNativeSnapshotPerformance` with `go test`). It compares 100- and 1,000-record pages with cold and warm response caches, reporting request counts, response bytes, largest responses, Go allocations and elapsed time, and checks that all full-record fingerprints agree.

`TestNativeFamilyMembershipPerformance` compares the original projected family catalog, bounded membership queries with complete native reads, and adaptive matching hints across narrow, one-batch, quarter-tree, half-tree and whole-tree selections. It reports cold/warm request counts, response bytes, allocations and elapsed time and checks identical enrichment hints. Unrelated synthetic note mutations invalidate the native response cache before each strategy, outside the measurements. The membership contract compares full snapshots and adaptive hints in owner and guest scopes, including asymmetric links and private child references.

## Release archives

```sh
make dist
```

[GoReleaser](https://goreleaser.com) builds snapshot archives from `.goreleaser.yaml` into `dist/` without publishing: Linux, macOS and Windows on amd64 and arm64, with `CGO_ENABLED=0`, tar.gz for Linux/macOS and ZIP for Windows, and SHA-256 hashes in `checksums.txt`. Each archive contains the binary, license, third-party notices, README, the usage and design documents, and the command reference that GoReleaser generates before packing. File timestamps come from the commit, so rebuilding a commit gives identical archives. The Makefile pins the GoReleaser version and runs it with `go run`, so the main `go.mod` gains no dependencies.

`make dist` then runs `make bundle`, which packs the Claude Desktop extension `grmps_v<version>.mcpb` from the binaries already in `dist/`: an [MCP Bundle](https://github.com/modelcontextprotocol/mcpb/blob/main/MANIFEST.md) holding `scripts/mcpb-manifest.json` with the release version, the macOS universal binary, the Windows amd64 binary, the license and the third-party notices; the manifest's `user_config` form supplies the sign-in environment of `grmps mcp` and its optional `GRAMPS_FOLDER`. `scripts/mcpb.py` needs only `python3`, not the Node `mcpb` tool, adds the bundle's hash to `checksums.txt` and takes entry times from the binaries, so the bundle is reproducible too. The bundle holds only macOS and Windows binaries, and they are unsigned: before releasing a change to the manifest, install a snapshot bundle in Claude Desktop on both.

Run `make check` and build on native Linux, macOS and Windows before distributing their binaries. Cross-compilation verifies compilation; native tests verify locks and session storage. Building archives does not publish a release.

## GitHub releases

1. Push a version tag such as `v0.1.0`. The release workflow runs the checks workflow, then GoReleaser with the same configuration builds the six archives and `make bundle` packs the extension.
2. The workflow verifies `checksums.txt`, runs the packaged Linux amd64 command, checks the extension's manifest version and binaries, attests the archives and the extension when the repository is public, and uploads them with their checksums to a draft GitHub release, marked as a prerelease when the tag contains a hyphen.
3. Review the draft's assets and generated notes, then publish it. The workflow never publishes.

The release goes to the repository running the workflow; no owner name is configured in it.
