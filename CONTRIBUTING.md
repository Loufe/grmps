# Contributing

The project's rules, for people and AI assistants alike, are in [AGENTS.md](AGENTS.md); read them before your first change.

## Setup

You need Git, Make and [Go](https://go.dev/doc/install). In a clone:

```sh
make hooks   # the pre-commit hook then runs make check-fast: lint and short tests, offline
make build   # writes bin/grmps
```

## Changes

Work on a branch, with tests and any help text the change affects. Run `make check` before opening a pull request against `main`, and say what changed and why. CI repeats the checks on Linux, macOS and Windows and runs the contract suites against a real Gramps Web API; see [maintaining](docs/maintaining.md) for those and [architecture](docs/architecture.md) for where code belongs.

## Bugs

Open an issue with `grmps --version`, the server versions from `grmps capabilities`, the command, and what you expected and saw. Reproduce with synthetic data: no credentials, tokens or real family records.
