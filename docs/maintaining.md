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

On pushes to `main` and on pull requests, GitHub Actions runs the repository checks (`make check-repo`) and lints the workflows with actionlint and ShellCheck on Linux. It lints Go and runs the tests, vulnerability scan, build and CLI smoke checks on Linux, macOS and Windows. Routine runs use the race detector on Linux. The release workflow enables it on all three platforms before building archives.

Both contract profiles share one Ubuntu 24.04 job. It skips Docker when all changes are to `README.md`, `CONTRIBUTING.md` or Markdown under `docs/`. Release tags and runs without a verifiable base commit always run both profiles. No production tree or saved login is used.

## Schemas

The embedded OpenAPI document, offline query catalog and field titles in `internal/resource/schema` come from `scripts/generate-openapi.py`, `scripts/generate-query-model.py` and `scripts/generate-field-titles.py`, run inside the pinned image. The contract suite checks that all three match; `make schemas` rewrites them. The query generator reads the native query registries of the image's Gramps and `gramps-object-query-language`, never a database or writable-field schema. The titles generator reads the English titles of the image's Gramps object schemas (`get_schema()`), which the API does not serve, for text output. The OpenAPI generator requests the schema from an in-process disposable API with private temporary configuration and databases and accepts no server URL; its output preserves upstream object order. Every disposable server's schema is also compared with the embedded document, and native contracts exercise the advertised columns, hops and collection counts and the GOQL comparisons.

## API upgrade

`schema.OpenAPIVersion` and `schema.GrampsVersion` name minor releases, never a patch ([rule](../AGENTS.md#server-first)). The contract image is one release of those minors: the generator scripts check its exact package versions, the embedded documents record them, and line numbers in source citations refer to its source.

1. For a new minor, change `schema.OpenAPIVersion` (and `schema.GrampsVersion` for a new native minor). For a new minor or another release of the current one, change the contract image pin and the generator pins together, and recheck cited lines and [server gaps](design.md#server-gaps) against its source.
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

[GoReleaser](https://goreleaser.com) builds snapshot archives from `.goreleaser.yaml` into `dist/` without publishing: Linux, macOS and Windows on amd64 and arm64, with `CGO_ENABLED=0`, tar.gz for Linux/macOS and ZIP for Windows, and SHA-256 hashes in `checksums.txt`. Each archive contains the binary, license, third-party notices, README, the usage and design documents, and the command reference that GoReleaser generates before packing. File timestamps come from the commit, so rebuilding a commit with the same Go toolchain gives identical archives. The Makefile holds the only GoReleaser pin and runs it with `go run`, so the main `go.mod` gains no dependencies.

`make dist` then runs `make bundle`. The packer uses the GoReleaser binaries, includes the license and notices, and adds each bundle's SHA-256 to `checksums.txt`. Entry times come from the release binaries, so the bundles are reproducible with the same Go toolchain and Python zlib build. `scripts/check-dist.sh dist` verifies the result on Linux amd64; the checks workflow runs it after a snapshot `make dist`.

- The Claude Desktop `grmps_v<version>.mcpb` uses `scripts/mcpb-manifest.json` and the macOS universal and Windows amd64 binaries. The binaries are unsigned. Install a snapshot in Claude Desktop on macOS and Windows before releasing a manifest change.
- The Windows x64 Codex `grmps_v<version>_codex_windows_amd64.zip` uses `scripts/codex/`, the released Windows amd64 CLI and the `grmps-codex` launcher GoReleaser builds. Before releasing a change to setup, import a snapshot in Codex desktop on Windows and confirm sign-in and a read through the plugin.

Run `make check` and build on native Linux, macOS and Windows before distributing their binaries. Cross-compilation verifies compilation; native tests verify locks and session storage. Building archives does not publish a release.

## GitHub releases

1. Push a version tag on `main` such as `v0.1.0`. The release workflow first checks that the tag is on `main` and that its version is available. It then runs the checks workflow and builds the tagged archives without restored caches. `scripts/check-dist.sh` verifies the assets.
2. A separate publishing job downloads the assets, attests them when the repository is public, and publishes a GitHub release with the assets, checksums and generated notes. Tags containing a hyphen publish as prereleases.

The release goes to the repository running the workflow; no owner name is configured in it.
