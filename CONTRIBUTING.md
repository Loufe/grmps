# Contributing

The project's rules, for people and AI assistants alike, are in [AGENTS.md](AGENTS.md); read them before your first change.

## Setup

You need Git, Make and [Go](https://go.dev/doc/install). In a clone:

```sh
make hooks   # the pre-commit hook then runs make check-fast: lint and short tests, offline
make build   # writes bin/grmps
```

## Changes

Work on a branch, with tests and any help text the change affects. Run `make check` before submitting a change to `main`, and say what changed and why. See [maintaining](docs/maintaining.md) for CI and the Gramps Web API contract suites and [architecture](docs/architecture.md) for where code belongs.

## Bugs

Open an issue with `grmps --version`, the server versions from `grmps capabilities`, the command, and what you expected and saw. Reproduce with synthetic data: no credentials, tokens or real family records.
