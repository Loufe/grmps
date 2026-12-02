# Architecture

This document maps the code for contributors: where each responsibility lives, which packages may depend on which, and how a read and a write travel through the code. What the CLI guarantees is in [the design](design.md); the rules for changing the code are in [AGENTS.md](../AGENTS.md).

## Bird's-eye view

grmps is one executable, `cmd/grmps`, that talks to one Gramps Web API server over HTTP. The server owns the tree; the CLI keeps no database. Locally it stores login sessions, a write lock with its native-mutation fence, and the private plans, receipts and backups that its workflows produce.

A command is either a read or a write. Reads send safe requests and a fixed table of read-only operations through `gramps.Client`. Writes plan with the same client, then send every request that can change the tree through one `write.Session`, which holds the write lock. Offline collection readers decode RootsMagic, Gramps XML and GEDCOM exports into one graph that import planning compares with the live tree.

## Package ownership

A row covers the packages under its path unless they have their own row: `internal/collection` holds the `gedcom`, `grampsxml` and `rootsmagic` adapters and `readers`, the built-in set, and `internal/testutil` holds the fake server (`grampsfake`), its conformance scenarios (`grampsconformance`) and the other test helpers.

| Package | Responsibility |
| --- | --- |
| `cmd/grmps` | Executable entry point and signal handling |
| `cmd/grmps-codex` | Windows launcher for the Codex plugin’s MCP server |
| `internal/cli` | Command parsing, options, authentication setup and presentation |
| `internal/mcpserver` | The Model Context Protocol server: tool definitions, each tool's command line and the shape of its result |
| `internal/gramps` | Gramps Web HTTP transport, authentication, API errors and the table of read-only non-GET operations |
| `internal/jsoninput` | Exact-number JSON validation and decoding shared by transport and collections |
| `internal/fault` | Domain failure codes (invalid input, conflict, ambiguity, stale review, pending mutation) shared by every layer |
| `internal/resource` | Record types, JSON ownership, lookups and transforms |
| `internal/resource/schema` | Pinned Gramps Web API contract: embedded OpenAPI document, native query model and field titles, record schemas, input validation, native field differences and offline field discovery |
| `internal/resource/endpoint` | Native endpoint wrappers: server metadata and administration, sessions, capabilities and API coverage, exports, reports, OCR, faces, DNA, sync, calendar tokens, anniversaries, calculations, kinship, tree verification, timelines, bookmarks, name settings, transaction history and raw operation refusal |
| `internal/resource/research` | Read-only research views over a lookup: person, family, event, place, citation, media and source details with selectable sections and evidence levels, place hierarchies, and person and place timelines |
| `internal/review` | Read-only profile, task and audit workflow composition |
| `internal/audit` | Evidence quality, review dispositions and duplicate identities |
| `internal/audit/repair` | Reviewed audit finding tasks and mechanical repairs, rechecked by a fresh audit |
| `internal/dates` | Native date parsing, calendars, intervals and anniversary date selection |
| `internal/nativecode` | Gramps native type values and code tables (gender, citation confidence, event role), shared by validation, record summaries and text output |
| `internal/gedcomdate` | GEDCOM date parsing into calendar, era, written year and precision components |
| `internal/identity` | Provider identifiers and text comparison keys shared by collection adapters and live records |
| `internal/planmodel` | Shared reconciliation inputs, saved plan/recovery model and review metadata |
| `internal/write` | Guarded record writes: sessions, review hashes, guarded execution and native transaction effects |
| `internal/write/settings` | Reviewed tree settings writes: administration, bookmarks, saved filters, name formats and surname groups, researcher metadata, and calendar and device sync tokens |
| `internal/write/native` | Fenced server-side operations: imports, restores and syncs, undo and tree maintenance, with their receipts and fence recovery; raw API calls under the write lock |
| `internal/write/merge` | Reviewed record merges with vital-event selection, batched duplicate merges and tag merges, with merge readback and recovery |
| `internal/write/media` | Media uploads that verify the stored original before writing metadata and attachments, resumable from an uploaded record, verified original replacement, reference link planning and face tags |
| `internal/write/reconcile` | Saved collection reconciliation plans: preparation, phased checkpointed apply, checks, and upload and primary-event recovery |
| `internal/write/lock` | Process-safe write and session locks, owner metadata and the native-fence write barrier |
| `internal/backup` | Read-only tree export, media archive and media mirror backups to local files |
| `internal/collection` | Offline collection models, shared adapter read options and finishing (media inspection, unchanged-source check), format adapters and native decimal-coordinate validation |
| `internal/importplan` | Collection matching, conversion, comparison and review |
| `internal/graph` | Relationship edge orientation shared by collection selection and live graph reads |
| `internal/gazetteer` | Bounded read-only external gazetteer clients |
| `internal/job` | Native background-job observation and artifact downloads |
| `internal/output` | JSON/text formatting and result projections |
| `internal/observe` | Workflow diagnostics shared by collection reads and live record workflows |
| `internal/connect` | Session selection, saved login reads, saves and removal, and opening the read client and write runtime |
| `internal/config` | Session paths and credential persistence |
| `internal/stagedfile` | Private temporary snapshots of checked local files, shared by media uploads, native imports and reconciliation |
| `internal/atomicfile` | Durable publication and no-clobber creation of private local files |
| `internal/fileinput` | Regular-file validation, context-aware local input, gzip detection and byte digests |
| `internal/testutil` | Synthetic Gramps and RootsMagic fixtures and shared write test helpers |
| `internal/contract` | Integration tests against a disposable native server |
| `cmd/gendocs` | Generated command reference |
| `cmd/gennotices` | Generated third-party notices |

Other places to look: commands live in `internal/cli`, mostly one file per command or command group; shared help topics in `internal/cli/topics.go`; the read-only operations in `internal/gramps/operation.go`; the send rule in `internal/write/send.go`.

## Layers

`TestModulePackageLayers` in `internal/cli/package_dependencies_test.go` is the source of the imports allowed between module packages: `allowedPackageImports` lists each production package's permitted imports, and a package absent from it may import no other module package. Test files are not checked.

From the top:

- `cmd/grmps` and `cmd/gendocs` are the only importers of `internal/cli`.
- `internal/mcpserver` imports no module package: it runs commands only through the runner `internal/cli` gives it.
- `internal/cli` is the only importer of `internal/connect`, so no other package opens a client for a saved session. Packages that own printed documents use `internal/output` for their text layouts. The formatter and layout helpers depend only on JSON and date primitives.
- `internal/connect` is the only importer of `internal/config`, whose session files store the client's token type, so no other package touches saved sessions.
- Workflow packages (`internal/write` and its subpackages, `internal/review`, `internal/audit`, `internal/backup`, `internal/importplan`) build on `internal/resource` and `internal/gramps`. `internal/write` imports none of its subpackages except `internal/write/lock`.
- `internal/resource` and its subpackages hold records, schemas and endpoint wrappers over the client.
- `internal/gramps` imports only `internal/jsoninput`.
- Collection adapters under `internal/collection` import neither `internal/gramps` nor `internal/resource`: they read files and never the server.

## How a read flows

1. The command in `internal/cli` binds its flags, runs its local checks and calls `runRead` (or `runPartial` for a read that prints what it retained on failure, or `runDelivery` for one that writes bytes to a file or standard output).
2. `runRead` opens the client with `connect.Client`, which loads the saved session, builds the client with `gramps.New` and returns only the `*gramps.Client`, dropping the `gramps.Writer` that comes with it.
3. The read function calls the owning package, such as `internal/resource`, `internal/resource/research`, `internal/review` or `internal/audit`, with that client.
4. `Client.Do` sends GET, HEAD and OPTIONS, and the non-GET operations in `readOnlyOperations` in `internal/gramps/operation.go` (record queries, the DNA parser, OCR, exports, reports, the media archive, tree verification, search indexing and dry-run imports). It refuses any other request before dispatch. `TestEveryReadOnlyOperationIsAPinnedAPIOperation` checks each row against the pinned OpenAPI document.
5. `runRead` passes the value to `outputValue`, which formats it with `internal/output`: JSON or text, projections and jq.

## How a write flows

1. The command binds its flags, runs its local checks and calls `runWrite` (any `write.Result`) or `runMutation` (a single-record `write.MutationResult`).
2. Both open the runtime through `writeRuntime`, which checks a required `--expect` confirmation and calls `connect.Runtime`. That builds the client with `gramps.New`, keeps its `gramps.Writer` and passes it to `write.NewRuntime` with the shared lock path, lock timeout, write limits and lock owner. Outside the test helpers in `internal/testutil`, only `internal/connect` calls `gramps.New`, and it hands the Writer only to `write.NewRuntime`.
3. The owning package (`internal/write` or one of its subpackages) plans with `Runtime.Client()`, without the lock. A dry run returns the preview; reviewed writes hash it for `--expect`.
4. Execution acquires a `write.Session` with `Runtime.Acquire`, which takes the write lock in `internal/write/lock`; `Runtime.Recover` takes it to finish an operation behind a pending native fence and cannot start a new mutation. A session reads through `Session.Client()`, which cannot send a change.
5. Before sending, the workflow obtains a `write.Change`: `Session.Declare` (or `Session.DeclareSteps`, which counts a plan's steps) takes the records the workflow may change, refuses a count that would take the session's declarations past `--max-record-changes` and returns a Change that permits that many sends; `Session.Fence` publishes a durable native fence first; `write.Exempt` names an uncounted kind of send, which Send does not match against the request. A batch or plan declares once and runs every step under that Change. Record steps then send each update conditionally, as the [design](design.md#rules) describes.
6. `Session.Send` checks that the session is live and the change is valid, uses one of a declaration's sends, sends through `gramps.Writer.Do`, the only sender of a request `Client.Do` refuses, and classifies a failure once as not sent, refused or possibly committed.
7. The workflow reads back and verifies the stored result, closes the session to release the lock and returns the outcome, receipts and diff. `outputWrite` prints the outcome with the value under `result`, and a formatting failure after the write still reports the outcome.

## How a tool call flows

`grmps mcp` (`internal/cli/mcp.go`) gives `internal/mcpserver` a runner; each tool call builds one command line, which the runner executes in the same process with `cli.Run`, under the `Scope` (`internal/cli/scope.go`) of the tool's class. Read tools open no write runtime, the write tool refuses a write that needs `--expect`, and every class has only the commands in `mcpCommands` and is `Remote`: it keeps the environment's server, account and write limits, and names local files only inside the one folder in `Scope.Folder`, from `GRAMPS_FOLDER` or the bundled plugin's saved browser setting. `checkToolFolder` keeps it apart from the session directories. Before the command runs, `checkRemote` places every path declared through the path helpers in `flag_types.go` and `scope.go` inside the folder, with links resolved, or refuses it, as `localFile` does for `@FILE`; a read tool saves no file. Without a folder, commands that need a path are hidden from listings and explain how to configure one when called. A call whose environment sets no `GRAMPS_MAX_RECORD_CHANGES` gets `toolRecordChanges`. `internal/mcpserver` bounds what a call keeps (`Capture`) and writes to the server log what a result may not deliver ([recovery](design.md#recovery)). The rules live in the command tree, where `scope_test.go` tests them once, so a tool can do nothing its command line could not do under that scope.

## Output

- **Server documents stay objects.** Records, patches, request bodies and responses passed through are `resource.Object`: unknown fields are kept, numbers stay exact and keys print sorted.
- **Documents grmps authors are structs.** Previews, results, reports and failure details are declared beside the function that builds them and print in field declaration order, identity first. Fields copied from a server record stay an embedded `resource.Object`, which prints after every typed field, so a document led by a record's identity names it in typed fields, as `media upload` does with a `resource.RecordRef` and `resource.Summary.Detail`. They have no `MarshalJSON` of their own; the only one in the code writes the saved plan's versioned envelope.
- **Typed documents render their own text.** The owning package implements `output.Text` beside the document and uses the shared layout helpers. Reads and writes hand the formatter an `output.Text`, so a document without a view does not compile, and for unprojected text it calls `RenderText` with an `output.Layout` that keeps the first write error. Native `resource.Object` and `resource.Objects` pass-through and unchanged responses in `output.NativeData` use the generic renderer; a full document that `--result record` selects shows as data through `output.WriteData`. Projections use data text over JSON, preserving every selected field. A write renders its outcome, record changes and recovery before the result's view.
- **The command names the flags that read more.** A view says only that a listing is incomplete. The command marks each flag that bounds its read with `boundFlag`, naming the result field that reports the bound, and the text view, or the `--jq` notice, ends with the `output.More` hint built from the fields that are false. A section that the result's own fields cannot report, such as a `--linked-limit` section, still names its flag.
- **Text shows only what JSON holds.** A document's text may leave fields out and format them, but prints no value its JSON lacks: an unexported or `json:"-"` field the text prints only formats values the JSON holds, as a `resource.Type.Title` beside the record's summary does. A write's record changes are the one value text prints by default that JSON reports only with `--result diff`.
- **A document cannot fail to encode because of what the server sent.** A map embedded beside typed fields holds only keys grmps chooses, none of them a typed field's name; a value whose keys the server chooses goes under a key of its own, such as `record` or `attribute`.
- **Recurring shapes are shared.** `resource.RecordRef` names a record and `resource.Type.Title` gives its one-line title; `resource.TitledRef` holds both for a document without a summary of the record. `resource.Listing[T]` reports `records`, `count`, `total` and `complete`. Paged server reads and local collections add paging fields through `resource.Page[T]`; `resource.Documents[T]` and `resource.DocumentPage[T]` show records that have their own views. `planmodel.RecordDiff` holds one record's changes. `write.PreviewHead` supplies `dry_run` and `review_hash`, and a plan that can refuse adds `can_apply`. The import preparation report declares the same fields itself because it sits below `internal/write`. `job.Report` supplies `job_id`, `state`, `complete` and `result`. `write.StepsPreview`, `write.StepLabel` and `write.BatchProgress` describe planned steps and batches.
- **Change entries stay objects.** In `{"field","from","to"}` an absent side and a null side mean different things, and both must survive a saved plan's round trip.
- **One encode path.** Printed and reviewed documents share the JSON encoder behind `resource.Encode`, preserving their field order and exact numbers. Local state files, such as the config, lock owner, fences and audit acceptances, are outside the rule, as are the encodings whose hashes saved mappings and plans store, which keep `encoding/json` so those values do not change: `collection.EncodeBundle`, `importplan.BundleHash` and the fingerprints in `internal/importplan/fingerprint.go` and `compare.go`. `resource.Digest` and `planmodel.Hash` hash canonical JSON, so a review hash does not depend on a value's Go type or field order. `planmodel.SavedHash` hashes a saved format's own bytes, for the import receipts and fences that store it.
- **A JSON write report holds its outcome first, then its document under `result`** (layout: `grmps help writes`). `writeReport` in `internal/cli/root.go` composes it on standard output, after a failure too; `errorDocument` in `internal/cli/errors.go` composes the standard error diagnostic of `--error-format json`. A document of any keys or JSON type cannot collide with the outcome.

## Testing

Command tests call `execute` in `internal/cli`, which runs the whole command, flags to output, against the fake server in `internal/testutil/grampsfake` ([the rule](../AGENTS.md#tests)).

The fake is a record store. The scenarios in `internal/testutil/grampsconformance` pin it to the real server: `TestNativeConformance` runs them against the fake and `TestNativeFakeConformance` runs the same scenarios against the pinned server. The fake does not model server side effects such as jobs, imports or media processing; the [contract suites](maintaining.md#native-api-contract-tests) in `internal/contract` cover behavior that depends on them.

## Decided against

- **A declarative command specification.** Cobra's command tree is the only registry of commands, flags and help, and `cmd/gendocs` reads it. A second table describing commands would drift from it.
- **One package per command.** Commands stay together in `internal/cli` and stay thin; domain logic lives in the owning packages above. Per-command packages would export the shared command helpers and add packages without separating any responsibility.
- **A fake that models server side effects.** That would be a second implementation of the server to maintain, and tests would pass against behavior the real server may not have.
- **A guard test with a list of excused cases.** A test that scans the source for a forbidden call and carries a table of the functions allowed to make it is a lint exemption under another name, and the table grows. The structure enforces the rule instead: `gramps.New` fixes a client's tree pin and hooks, and code holding a client can neither set nor read its tokens, which only the client's own refresh, reload or sign-in replaces, so it cannot change them or the tree; a `gramps.Writer` comes only from `gramps.New`; saved tokens are reachable only through `internal/config`, which only `internal/connect` imports, so only it can build a client that sends them. That only `internal/connect` calls `gramps.New` is a convention: any package can build a client with no tokens, or with a token it found in the environment, and its Writer.
- **Interfaces ahead of need.** Packages take concrete types. An interface is added when a second implementation exists or a test must inject a failure, not to prepare for one.
- **One tool per command for assistants.** Some 290 tool definitions would fill an assistant's context before it read a record, and each would restate help. `grmps mcp` has a few shortcut tools for the common reads and three that take a command line, with command help as the reference.
- **Paths anywhere for an assistant.** An assistant connected through `grmps mcp` is not at this machine, so any path it named would be one on the computer running grmps; it reaches only the folder the user sets, through any directory junction the user placed there, and never removes local files, as `backup media --prune` does.
- **A separate instructions file for assistants.** The orientation is the `assistant` help topic, which the server sends when an assistant connects. A second document would drift from help.
