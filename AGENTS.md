# grmps

Standalone Gramps Web CLI, written in Go. Keep shared assistant guidance in this file. It is the one home for the project's rules and applies to every contributor, human or AI-assisted; other documents link here instead of restating them:

- [CONTRIBUTING.md](CONTRIBUTING.md): setup, submitting a change and reporting a bug.
- [docs/architecture.md](docs/architecture.md): package ownership, layers, how reads and writes flow, output types, the testing strategy and the designs decided against.
- [docs/maintaining.md](docs/maintaining.md): API upgrades, schema regeneration, contract suite mechanics and releases.
- [docs/design.md](docs/design.md): what the CLI guarantees, the server gaps and recovery.
- [docs/mcp-files.md](docs/mcp-files.md): what an assistant connected through `grmps mcp` does with local files and what belongs to its own file tools.

If `AGENTS.local.md` exists, follow it as well. Git ignores it; it holds machine-specific instructions such as account names, wrapper commands and push destinations. From a linked worktree, look for it in the main checkout (the parent of `git rev-parse --path-format=absolute --git-common-dir`).

## Commands

```sh
make hooks                                 # once per clone; the pre-commit hook then runs make check-fast (lint and short tests, offline)
make build                                 # writes bin/grmps
make review-duplication                    # optional, more sensitive clone detection for review
go test ./internal/cli -run '^TestName$'   # focused tests while working
make check                                 # before submitting a change
make notices                               # after changing dependencies; make check fails while THIRD_PARTY_NOTICES is stale
make docs                                  # renders command help into docs/cli.md
```

## Private data

- Keep genealogy research, family exports, media, backups, saved plans, correspondence, audit dispositions and credentials outside this repository; they belong in the separate private genealogy workspace. Git ignores are a safeguard, not permission to store private inputs in the checkout.
- Use synthetic people, record identifiers and evidence in help, documentation, examples and test fixtures, with reserved example domains for contact details and URLs; never copy real family records, correspondence, audit dispositions or saved research plans into this source repository. `TEST-123` is an illustrative FamilySearch identifier, not a retrieved person.

## Identity and credentials

- Commit under your own Git identity without changing shared global or repository Git settings. AI-assisted changes follow the same rules; the person submitting them is responsible for reviewing them.
- Use your own Gramps account and saved session (`--account NAME` or `GRAMPS_ACCOUNT`); never borrow another person's session.
- Gramps sessions live in the operating system's configuration directory under `grmps/`. Never print tokens or commit session files.
- Tests use temporary local servers and synthetic data, never a real tree.

## Worktrees

Make each change on its own branch. When several changes are in progress, give each its own worktree (`git worktree add .worktrees/NAME -b NAME`; Git ignores `.worktrees/`) and remove it with its branch once the change has landed.

Never use `git stash`: the stash is shared by every worktree, so a pop after a stash that saved nothing applies another session's entry. Copy files aside instead.

## Code

- **No backward compatibility.** Replace interfaces outright and update all callers in the same change.
- Put code in the package that owns its responsibility, as listed in the [package ownership table](docs/architecture.md#package-ownership): shared record logic in `internal/resource`, write workflows in `internal/write`.
- Commands open the client through `runRead` for reads and `runWrite` or `runMutation` for writes. A command that fits neither asks `internal/connect` for a read client or a write runtime; besides these it hands out only the saved `Login` the auth commands replace, which never returns its tokens.
- Add an import to `TestModulePackageLayers` in `internal/cli/package_dependencies_test.go` only when the dependency belongs there; otherwise move the code.
- Keep server documents as `resource.Object`, preserving unknown JSON fields and exact numbers. Give a document grmps authors a named struct beside its builder, using the shared types in [output](docs/architecture.md#output).
- Declare a flag or argument that names a local path with `fileFlag`, `directoryFlag`, `savedFileFlag`, `outputFlag`, `pathFlag`, `pathArgument` or `savedArgument`: the declaration is what confines the path to the folder of an assistant connected through `grmps mcp`, and says whether the command reads or saves it. A new top-level command is unreachable there until it is added to `mcpCommands` in `internal/cli/mcp.go`.
- **Never add lint exemptions**, in any code, including tests and fixtures. Do not add suppression directives, configuration exclusions, ignored rules, or weaker limits to bypass a finding; fix the code instead. A test that enforces a rule by listing the functions excused from it is an exemption too; change the structure so nothing needs excusing.
- Before reopening a design, read [Decided against](docs/architecture.md#decided-against).

## Reuse and review

- Before adding a workflow, find the closest existing command and trace its callers through preparation and execution. Search for the operation and the record types it touches, even when other commands use different names.
- Give each rule one owner. If a change to selection, reference resolution, ordering or recovery would require matching edits in two paths, share that decision and keep the differences with the callers. Let the owning type interpret its indexes and sentinel values. Prefer straightforward Go to abstractions that only share error handling or boilerplate.
- Prepare unchanged input once per workflow. Pass parsed operations and validated patches forward instead of discarding them or converting them back to flag strings or JSON. Keep mutable inputs independently owned and repeat checks that depend on fresh server state or the write lock.
- Before parallel work, assign each shared operation to one agent and tell dependent agents which API to use. Flag overlapping work before adding a helper. The coordinator reviews the combined diff for competing implementations.
- Review the complete diff and affected callers. Remove superseded paths and redundant copies. For substantial changes, say in the handoff or commit what was reused, what was consolidated and why similar paths still need to differ. The optional duplication scan finds similar syntax within packages. Review the underlying rules across packages too.
- Check the net production line count across all affected packages. For features, explain substantial growth beyond the distinct new behaviour. A behaviour-neutral commit must not increase production lines unless it names the duplicated rule that now has one home.

## Server first

Pin the server's minor release, never a patch: `schema.OpenAPIVersion` and `schema.GrampsVersion` name a MAJOR.MINOR, grmps must work on every release of it, and server source is cited without a version number. Only the contract image is one concrete release.

Before adding client validation, verification or a guard, read the pinned server source (the contract image's gramps-web-api). If the server already enforces it (request bodies with 400, query arguments with 422, the `/query/` grammar, write responses carrying stored state, index recomputation, undo conflicts), rely on it and map its error. Add client logic only for a cited gap, a server file and line or a failing contract test: list it under [server gaps](docs/design.md#server-gaps), name it in a comment where it is handled and keep one contract test that fails when upstream fixes it. A cheap read of server state that lets a command fail before slow work is a preflight, not a guard: it needs a comment naming the work it saves, not a server gap.

## Audit design

**Never implement or extend persistent suppression of individual audit findings or records. This rule has no exceptions.** Derive findings from current Gramps records and rule inputs. A second copy of data, a fingerprint, an allowlist, or an `ignored` or `accepted` marker must never control whether a finding appears on later runs. This applies to files, databases, caches, and Gramps metadata. Fix recurring false positives in general rule logic. Saved audit reports and repair previews may support offline comparisons and review of proposed batches. They must never suppress a finding in a fresh audit.

## Writes

- Write only through the Gramps Web API's typed endpoints: record create/update/delete, merges, importers, media and jobs. **Never hand-compose native transaction payloads (`POST transactions/`), and never reach the Gramps database or server files directly.** When a typed endpoint cannot express a change or preserve a property, record the gap as an upstream Gramps Web API request instead of working around it with a transaction. Reading `transactions/history/` is fine.
- Use the shared write runtime for locking and verified execution: acquire one `write.Session` from `write.Runtime` for a complete mutation workflow and keep its lock across fresh checks and verified execution.
- Send every request that can change the tree or its settings with `write.Session.Send`, under a change from `Session.Declare`, `Session.Fence` or a named `write.Exemption`; read through `Session.Client()`. For a non-GET request that changes neither the tree nor its settings, add a row to the read-only operations table in `internal/gramps/operation.go` instead of sending around it.
- When changing writes, preserve reciprocal relationships, evidence metadata, no-op behaviour and recovery handles.

## Tests

- Test each behaviour once, through the command tree (`execute` against `grampsfake`). Add a package test only for what a command cannot reach: pure functions, injected failures, concurrency.
- Checks often run on a loaded machine; give timing-dependent tests generous deadlines.
- **The native contract suites (`make test-contract`, `make test-contract-queued`) are extremely resource-intensive. Do not run them routinely, speculatively, to double-check a change or because they are available.** Each test starts its own Gramps Web API container, and a full run takes many minutes of heavy CPU, memory and disk use. Run both profiles only before pushing a change to native write, import, transport or recovery behaviour or to the contract suite itself, once per change, after focused tests and `make check` pass.
- **Subagents and other delegated agents must NEVER run heavy validation.** They run only focused, lightweight tests and builds. Full lint, test and race suites, native contract tests, container-based checks and release builds belong exclusively to the coordinating session. This includes checks started by Git hooks: the coordinator makes commits when their hooks run heavy checks. Agents report which broader checks their changes require; they do not run them, in whole or in part.

## Help and documentation

- Command help is the command reference. Edit the Cobra definitions; `make docs` renders them into `docs/cli.md`, which Git ignores and the release build regenerates for the archives.
- State each fact once and link to it: rules in this file, command behaviour in command help, concepts shared by many commands (write results and recovery, output, input) in the help topics in `internal/cli/topics.go` (`grmps help NAME`), workflows in `docs/usage.md`, guarantees, server gaps and recovery in `docs/design.md`, code structure in `docs/architecture.md` and maintainer procedures in `docs/maintaining.md`.
- Help Short: at most 14 words. Long: aim for 60 words, at most 100; help topics are exempt. Flag usage: aim for 15 words, at most 25. `TestHelpTextStaysWithinLengthCeilings` enforces the ceilings.
- In help, avoid filler such as "exact", "explicitly" and "native" unless contrasting, and use US spelling.
- Do not hard-wrap prose unless the format requires it; never hard-wrap PR descriptions, commit messages, or help text.
- README edits must not increase its word count; offset additions with cuts.
