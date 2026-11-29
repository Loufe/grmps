# <img src="docs/logo.svg" alt="" width="36" height="36" align="absmiddle"> grmps

A command-line client for [Gramps Web](https://www.grampsweb.org/), written in Go.
Use it to research a tree, edit records, merge duplicates, inspect RootsMagic,
Gramps XML and GEDCOM collections, and apply reviewed imports with resumable progress.

- Read people, families, events and evidence, individually or in batches.
- Preview typed writes, preserve untouched fields and verify stored results.
- Review duplicate merges with an explicit survivor and accepted field losses.
- Inspect RootsMagic `.rmtree`, Gramps XML and GEDCOM 5.5/5.5.1/5.5.5/7 files offline, including legacy UTF-16, Windows-1252 and ANSEL.
- Match selected branches to existing records and apply reviewed import plans.
- Manage native research tasks, media, backups and record history.
- Audit evidence gaps, transcription coverage and duplicate candidates with scoped repair suggestions.
- Give an AI assistant such as Claude Desktop the tree with `grmps mcp`.

## Install

With Go 1.27.4 or newer:

```sh
go install github.com/Loufe/grmps/cmd/grmps@latest
```

This puts `grmps` (or `grmps.exe` on Windows) in `$(go env GOPATH)/bin`; make sure that directory is on your `PATH`. Run the same command again to update. Check the installed version with `grmps --version`.

[Release archives](https://github.com/Loufe/grmps/releases) contain standalone executables for Linux, macOS and Windows on amd64 and arm64, with SHA-256 checksums.
Before extracting, verify with `sha256sum --ignore-missing --check checksums.txt` (macOS: `shasum -a 256 --ignore-missing --check checksums.txt`). On Windows, compare `Get-FileHash .\ARCHIVE.zip -Algorithm SHA256` with its entry in `checksums.txt`. Put the executable on your `PATH`.
Replace the executable to update; restart any long-running CLI processes. Configuration and login sessions are stored separately and survive updates.

To build from a source checkout, run `make build` (or `go build -trimpath -o grmps ./cmd/grmps`); `make build` writes `bin/grmps`.

## Connect

The embedded schema and contract tests target Gramps Web API 3.26.1 with Gramps 6.0.8. Other versions have not been verified by the contract suite; `grmps capabilities` compares a server's versions and advertised API with this pinned contract.

Use the URL of your own Gramps Web installation:

```sh
grmps auth login --url https://gramps.example.org --username YOUR_USERNAME
grmps auth status --check
grmps status
grmps people list
grmps people show I0001 --sections names,events
```

`grmps --help` lists every command, and `grmps help COMMAND` explains its flags, input formats and examples.

Login prompts for a hidden password and saves the session locally. Commands use your server account's permissions; `grmps auth status --check` shows its role. For named accounts, token imports, tree selection and single sign-on, see `grmps auth --help`.

Output is readable text on a terminal and JSON when piped or redirected. `grmps help output`, `grmps help input` and `grmps help writes` describe output formats, record references and file input, and how writes are previewed, limited and reported, including exit codes.

## Shell completion

Load Bash completion in the current shell:

```sh
source <(grmps completion bash)
```

`grmps completion zsh`, `fish` and `powershell` generate scripts for those
shells; their help explains installation. Completion needs no login or server,
suggesting fixed choices and local paths. For inputs accepting literal text or
`@FILE`, start the path with `@`. `@-` reads standard input. Record IDs and
server-specific values require explicit input.

## Documentation

- [Usage, reviewed imports and recovery](docs/usage.md)
- Command reference: `grmps --help` and `grmps help COMMAND`. Release archives include the full reference as `docs/cli.md`; in a source checkout, `make docs` generates it.
- [Design, data-preservation rules and server gaps](docs/design.md)
- [Contributing](CONTRIBUTING.md), [architecture](docs/architecture.md), [maintaining](docs/maintaining.md)

## License

Copyright (C) 2026 lou

grmps is free software: you can redistribute it and/or modify it under the terms of the GNU Affero General Public License as published by the Free Software Foundation, either version 3 of the License, or (at your option) any later version. It is distributed in the hope that it will be useful, but WITHOUT ANY WARRANTY; without even the implied warranty of MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See [LICENSE](LICENSE) for the full text.

Third-party components and adapted code keep their own licenses; see [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES).
