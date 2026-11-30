# <img src="docs/logo.svg" alt="" width="36" height="36" align="absmiddle"> grmps

Gives an AI assistant your [Gramps Web](https://www.grampsweb.org/) family tree. An unofficial MCP server and CLI in one self-contained binary, with no telemetry.

## Why

- **Record as you research.** An assistant that works in your browser saves what it finds straight to your tree: sources, citations, events and media, each write previewed and checked against what the server stored.
- **Bring in a branch at once.** When there are many new people and sources, copying them one by one takes too long. Download the tree from Ancestry with [RootsMagic](https://www.rootsmagic.com/ancestry), media included; grmps reads that file directly, or any GEDCOM or Gramps XML, matches it to the records you already have and imports the branches you review.
- **Keep it sound.** Audits find evidence gaps and duplicates, a merge shows every field it would lose, and backups go to a folder you choose.

## Install

grmps needs an account on a Gramps Web server and is tested against Gramps Web API 3.26.0. Desktop Gramps alone is not supported.

Desktop AI apps: [Claude Desktop](https://support.claude.com/en/articles/10949351-getting-started-with-local-mcp-servers-on-claude-desktop) installs the `.mcpb` bundle from [Releases](https://github.com/Loufe/grmps/releases/latest), which asks for your server, login and a folder for files; for ChatGPT desktop, see [AI assistants](docs/usage.md#ai-assistants).

For imports, scripts and agents with a shell, get a binary from the same page, or build with Go:

```sh
go install github.com/Loufe/grmps/cmd/grmps@latest
```

## Use

In a desktop app, ask about your tree. In a terminal:

```sh
grmps auth login --url https://gramps.example.org --username YOUR_USERNAME
grmps search Rossi --type person
grmps people show I0001
grmps people edit I0001 --given "Alex Jordan" --dry-run
grmps backup ~/gramps-backups
```

`grmps help` lists every command; together they cover the full API.

## Documentation

[Usage](docs/usage.md) · [Design](docs/design.md)

## License

[AGPL-3.0-or-later](LICENSE), without warranty. Copyright © 2026 the grmps contributors. Third-party code keeps its own license: [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES).
