# Contributing

This guide covers setting up a checkout, running the checks, submitting a change and reporting a bug. The rules for every contributor, human or AI-assisted, are in [AGENTS.md](AGENTS.md); read them before your first change.

## Setup

You need Git, Make and Go 1.27.4 or newer. The minimum in `go.mod` applies to development and release builds; automatic toolchain selection upgrades older Go installations. The native API contract suites also need a local Docker daemon, or rootless Podman through its Docker-compatible `docker` command.

In a clone of the repository:

```sh
make hooks
make build
```

`make hooks` points Git at `.githooks`, whose pre-commit hook runs `make check-fast`. `make build` writes `bin/grmps`.

Before adding examples, fixtures or local files, read [private data](AGENTS.md#private-data) and [identity and credentials](AGENTS.md#identity-and-credentials).

## Checks

[AGENTS.md](AGENTS.md#commands) says when to run each check. What each covers:

| Command | Covers |
| --- | --- |
| `make lint` | [golangci-lint](https://golangci-lint.run), pinned in the separate `tools/go.mod` module and configured in `.golangci.yml`: gofmt formatting, vet, staticcheck, error handling, complexity and size limits |
| `make check-fast` | `make lint` and short tests without the race detector, offline; the pre-commit hook runs it |
| `make check` | `make lint`, module tidiness, a current `THIRD_PARTY_NOTICES`, the test suite in shuffled order with the race detector, and a govulncheck scan of the production command |
| `make check-vuln` | The govulncheck scan alone, with the tool pinned in `go.mod`; it needs access to the Go vulnerability database |
| `make test-contract`, `make test-contract-queued` | The native API contract suites against disposable Gramps Web API containers; they are not part of `make check`, run only [when required](AGENTS.md#tests), and are described in [maintaining](docs/maintaining.md#native-api-contract-tests) |
| `make docs` | Renders command help into `docs/cli.md`, which Git ignores |
| `make notices` | Regenerates `THIRD_PARTY_NOTICES` |

## Submitting a change

1. Make the change on its own branch ([worktrees](AGENTS.md#worktrees)), with tests ([tests](AGENTS.md#tests)) and any documentation it affects ([help and documentation](AGENTS.md#help-and-documentation)).
2. Run the checks AGENTS.md requires for it.
3. Push the branch and open a pull request against `main`. Describe what changed and why, and list the checks you ran. The GitHub checks workflow runs on every pull request.

## Reporting a bug

Open a GitHub issue with the `grmps --version` output, the server versions `grmps capabilities` reports, the command you ran, what you expected and what happened. Reproduce the problem with synthetic data, and leave credentials, tokens, session files and real genealogy records out of the report.

Report security vulnerabilities privately as [SECURITY.md](SECURITY.md) describes, not in an issue.

## Further reading

- [Architecture](docs/architecture.md): package ownership, layers, how reads and writes flow, output types, the testing strategy and designs decided against.
- [Maintaining](docs/maintaining.md): API upgrades, schema regeneration, the contract suites and releases.
- [Design](docs/design.md): what the CLI guarantees, the server gaps and recovery.
- [Usage](docs/usage.md): workflows for users.
