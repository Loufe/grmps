# Using grmps

This guide covers workflows and concepts. `grmps help COMMAND` (or `--help`) is authoritative for each command's flags, input formats and guarantees; `make docs` renders the same help into `docs/cli.md`, which release archives include. [The design](design.md) records the preservation rules, server gaps and recovery behavior.

```sh
grmps people list --all
grmps people get I0001 --result record --jq '.primary_name'
grmps help import prepare
```

## Install and update

`go install` puts `grmps` in `$(go env GOPATH)/bin`, which must be on your `PATH`; run it again to update. Release archives hold one executable for Linux, macOS or Windows on amd64 or arm64. Before extracting one, check it against the release's `checksums.txt`:

```sh
sha256sum --ignore-missing --check checksums.txt       # Linux
shasum -a 256 --ignore-missing --check checksums.txt   # macOS
```

On Windows, compare `Get-FileHash .\ARCHIVE.zip -Algorithm SHA256` with the archive's line in `checksums.txt`. To update, replace the executable and restart anything still running the old one, such as an app's `grmps mcp`. Logins and configuration are stored apart from the executable and survive updates. `grmps --version` prints the installed version.

## Output and input

`grmps help output` describes output formats, `--result`, `--jq` and `--save`; `grmps help input` describes record references, `@FILE` and `@-` input and its size limit. `--error-format json` gives structured failures on standard error.

## Accounts and environment

Sessions are stored as plain text with owner-only permissions (mode 0600 on Unix, a protected owner-only ACL on Windows), including custom `GRAMPS_CONFIG_DIR`, `GRAMPS_CONFIG` and `--config` locations. Protect them and their backups as passwords, and use HTTPS for remote password logins. Flags override environment values, and saved sessions supply defaults when neither is set. With `GRAMPS_URL`, `GRAMPS_USERNAME` and `GRAMPS_PASSWORD` set, an unnamed session needs no `auth login`: the first command signs in, saves the login beside the default session, one per server and username, and signs in again when the server no longer refreshes it. `GRAMPS_TOKEN` takes precedence over them. Sign-ins, refreshes and `GRAMPS_TOKEN` check [the server's version](design.md#rules). Named accounts ignore the shared `GRAMPS_TOKEN`, `GRAMPS_USERNAME`, `GRAMPS_PASSWORD` and `GRAMPS_CONFIG` so they cannot borrow another account's credentials.

| Variable | Purpose |
| --- | --- |
| `GRAMPS_URL` | Server URL when no explicit URL is supplied |
| `GRAMPS_CONFIG_DIR` | Absolute root for default/named sessions, shared lock and recovery files |
| `GRAMPS_CONFIG` | Custom session file when no named account is selected |
| `GRAMPS_ACCOUNT` | Default named account |
| `GRAMPS_USERNAME` | Username for signing in from the environment, and for `auth login` when not supplied explicitly |
| `GRAMPS_PASSWORD` | Password for signing in from the environment, never saved; keep it private |
| `GRAMPS_TOKEN` | Access token for an unnamed session; keep it private |
| `GRAMPS_ACCOUNT_LOCKED` | Any value pins commands to the `GRAMPS_ACCOUNT` session: `--config` and `--account` with another name are refused |

`permissions` shows which administration actions the current token allows. Device sync tokens (`auth sync-token`) and calendar feed tokens (`anniversaries token`) are separate credentials; creating one writes the one-time secret to a new private file, which cannot be retrieved from the server later. Revoking a sync token stops future exchanges, but already issued short-lived logins stay valid until they expire.

`api` calls any endpoint with the current session; `grmps help api` lists what it refuses and the commands to use instead.

## AI assistants

`grmps mcp` serves the tree to an AI assistant over the Model Context Protocol. The assistant's app starts it on the computer running the assistant. `grmps help assistant` is the orientation the assistant receives when it connects, and command help is its reference.

- **Claude Desktop:** install the `grmps_vVERSION.mcpb` extension from the release. It contains grmps and asks for the server URL, username and password.
- **Claude Code:** `claude mcp add --env GRAMPS_URL=https://gramps.example.com --env GRAMPS_USERNAME=assistant --env GRAMPS_PASSWORD=PASSWORD --transport stdio --scope user gramps -- /path/to/grmps mcp`
- In **Codex desktop on Windows x64**, use **Add plugin** to install `grmps_vVERSION_codex_windows_amd64.zip` from the release. Open **Gramps Web → Set up**, follow the link, and sign in with a Gramps Web username and password in your browser. The page has an optional **Folder for files** setting. Return to Codex when the page says **Connected**.
- **ChatGPT desktop and Codex CLI** share manually configured MCP settings on the same computer. In the desktop app, go to **Settings → MCP servers → Add server** and choose **STDIO**. Use the absolute path to `grmps` as the command and `mcp` as its argument. Set the three environment variables shown below, save, and select **Restart**. [ChatGPT desktop setup](https://learn.chatgpt.com/docs/extend/mcp#configure-in-the-chatgpt-desktop-app)

  The Codex CLI can add the same entry for both clients.

  ```sh
  codex mcp add gramps --env GRAMPS_URL=https://gramps.example.com --env GRAMPS_USERNAME=assistant --env GRAMPS_PASSWORD=PASSWORD -- /path/to/grmps mcp
  ```
- **Any other app:** an entry with the downloaded binary as its command:

```json
{"mcpServers": {"gramps": {"command": "/path/to/grmps", "args": ["mcp"], "env": {"GRAMPS_URL": "https://gramps.example.com", "GRAMPS_USERNAME": "assistant", "GRAMPS_PASSWORD": "PASSWORD"}}}}
```

Give the assistant its own Gramps Web account with the role that fits what it should do; the server enforces that role whatever the assistant asks. An entry in a configuration file holds the password as plain text, so protect the file as a password. `grmps help mcp` describes the entry's settings, including its default write limit. To use a session saved with `auth login` instead of a password, set `GRAMPS_ACCOUNT` in the entry.

The assistant searches, reads and edits records, evidence, media, tasks and history with the same previews, limits and verification as a terminal. The app can approve read tools, ordinary writes and reviewed writes separately.

Claude Desktop uses the extension's **Folder for files** setting. Manual entries use `GRAMPS_FOLDER`. `grmps help assistant` describes file access and `gramps_help` lists available commands. Use `gramps_image` to show a Gramps media image or a region in the conversation. [MCP scope and limits](mcp-files.md#command-scope-and-limits) lists the terminal-only workflows, tool review fields and call limits. [Files for assistants](mcp-files.md) explains which files the tools use.

## Writing

`grmps help writes` describes write results, `--dry-run` previews and `--expect` review hashes, the write limits, failure recovery and exit codes. The CLI relies on the server's validation and write responses, except where a [documented gap](design.md#server-gaps) requires otherwise, and preserves stored fields it does not change. Unknown fields, JSON types and code ranges are checked by the server when each write is sent, so a reconciliation plan containing one fails at that step, after its earlier steps are applied. `"date": null` clears a date.

`--timeout` bounds each HTTP request (30 seconds by default); streamed uploads and downloads apply it to each stall rather than the whole transfer. `--deadline` bounds the whole command, including lock waits, and `--max-wait` bounds waiting for server jobs. Server jobs may continue after the CLI stops waiting.

## Reading and research

`TYPE get` returns full records and `TYPE show` research views; several references keep input order and return `records/count/total/complete`. References are Gramps IDs, native handles, `id:ID` or `handle:HANDLE`. `get` and `list` share one projection vocabulary (`--keys`, `--omit-keys`, `--profile` and `--extend`), and paged commands share `--limit` and `--all`; `TYPE list --help` describes both. Research views choose `--sections` and evidence depth (`none`, `citations`, `sources` or `repositories`); unselected data is not fetched; `--jq` selects their fields.

`schema TYPE` lists the fields a record type accepts, with examples and readable values, and `query-schema TYPE` the columns, hops and collections `query` accepts. Both work offline from the pinned API, so they need no login.

Research tasks are native sources tagged `ToDo`. `tasks list --subject person:I1 --status Open` filters tasks before paginating them, and `tasks show` expands each description and the records it concerns. Saved reconciliation plans can also create and edit tasks (see [the design](design.md#reconciliation-operations)).

Tree bookmarks are shared with desktop Gramps. The web interface keeps its own bookmarks in browser local storage; they are exchanged only through `bookmarks export` and `bookmarks import` files, which never remove or reorder tree bookmarks.

`dna parse` shows the native parser's reading of a segment table, with the rows it skips and the values it reads as 0, before `dna add-match` stores the table in an Association Note and cites a citation. The match preview lists every note Gramps Web reads for the match, including the notes of a shared citation.

### Queue a browser lookup

Use the signed-in browser or site tool for Ancestry and FamilySearch searches and image retrieval. When a lookup needs to wait for that access, check Gramps for an existing task about the same question. Use `tasks list --all` with repeatable `--subject` flags for the person, family, event or evidence record, and check related tasks by title. The default list includes open, in-progress and blocked tasks. Read candidates with `tasks show` to compare their actual scope.

Use `tasks edit` to extend an existing task. Create a new task only for uncovered work and link the relevant subjects. Give the browser user the site, known collection or record link, a date and place range, and what the original should establish. Record any known access restriction and the next step. After attaching the original and its checked reading, update the existing task with the outcome.

```sh
grmps tasks list --all --subject person:I0012 --subject event:E0030
grmps tasks show S0042
grmps tasks create "Find Maria Sample's baptism" --subject person:I0012 --subject event:E0030 --text "Search the Sampletown parish baptisms for 1880–1885 and check the parents named in the original." --dry-run
```

## Editing

Every record type uses `TYPE edit ID`. Edits apply `--input` as a recursive patch, then typed flags, then `--set path=value` in order, then list and link edits; `TYPE edit --help` lists the flags and order. Dates accept readable forms such as `1900-05`, `about 1850`, `--11-06` (unknown year) and `text:TEXT`. Tags accept `name:NAME`.

Repeated objects such as alternate names or URLs have no IDs. `TYPE items ID --list PATH` shows each item with a `sha256:` selector, which `TYPE edit-item ID --list PATH --select SELECTOR` uses to edit or delete that item; the selector stays valid when other items move.

```sh
grmps people items I1 --list alternate_names
grmps people edit-item I1 --list alternate_names --select sha256:... --add citation_list=C1
```

Events attach to people and families with a role. Detaching removes one role. To replace a person's selected birth or death, select the event to keep with `people attach-event --primary`, then detach the other; `--clear-primary` instead leaves none selected, and `people clear-primary` unsets a selection without removing references. Because the server recalculates a person's primary birth and death from event roles, the CLI refuses person writes that would change a reviewed selection (see [person primary events](design.md#server-gaps)).

```sh
grmps events detach E0001 --from person:I0001 --role Witness --dry-run
grmps people attach-event I0001 --event E0002 --primary death
grmps people detach-event I0001 --event E0001 --dry-run
grmps people clear-primary I0001 --primary birth --dry-run
```

Use `people sort-events` or `families sort-events` to order events by date. With `families reorder-children`, list every current child in the desired order. In the terminal, preview with `--dry-run`, then repeat the command with `--expect` and the preview's `review_hash`. In MCP, use the reviewed write tool. [MCP preview and approval](mcp-files.md#command-scope-and-limits)

Merges keep the first record. The preview lists every nonempty field the other record would lose, and each needs its own `--accept-discard FIELD`; conflicting external identifiers and different media originals block the merge. Under `changed` it lists each survivor value the merge replaces: the survivor becomes private if the other is, a family of Unknown type takes the other's type and a citation takes the confidence further from Normal, the lower when both are equally far. Refresh saved mappings or plans that reference a removed handle.

## Evidence audits

`audit rules` lists the checks offline. `audit run` inspects a profile, family, evidence record, source or the whole visible tree without changing anything, and reports findings with stable IDs, content hashes and a suggestion. Inspection arguments omit the program name and global flags; prefix them with `grmps` and any `--account` you use.

```sh
grmps audit run --subject person:I0030
grmps audit run --source S0011 --rule citation-locator-generic
grmps audit run --all --summary
```

To compare findings offline, save a complete JSON report before and after the work. Keep the tree, scope and rules the same in both runs.

```sh
grmps audit run --subject person:I0030 --format json --save before.json
# After the reviewed edits
grmps audit run --subject person:I0030 --format json --save after.json
grmps audit diff --before before.json --after after.json
```

A finding is a candidate for review, not an automatic correction. Act on it with ordinary edits, a guarded merge or a reviewed plan, or with `audit task` (record the finding in a research task) and `audit repair` (the few mechanical repairs), which rerun the same scope and need `--expect` from their preview. See the [audit design policy](../AGENTS.md#audit-design) for handling recurring findings.

```sh
grmps audit task sha256:... --subject person:I0030 --text 'Check the parish register' --dry-run
```

Use `audit plan-locators` to propose locators for blank citations from linked source text. Review the proposals, run `reconcile check` on the saved plan, then use `reconcile apply`. When a duplicate finding exceeds the record-change limit, use `audit plan-duplicates` to preview a subset that fits and review the supplied merge command.

Use `audit plan-import-dates --all --save import-dates.json` to propose batches of redundant import-date notes. The file has the audit findings under `records`, finding IDs grouped by review reason under `exceptions`, and the proposed `batches`. For one batch, run `notes delete --findings @import-dates.json --finding ID --dry-run`, repeating `--finding` for each ID in that batch. Review the fresh preview before applying it with `--expect` and `--progress`.

### Recognized wording

Five rules recognize only the fixed vocabulary below, ignoring letter case; other wording is not recognized. A recognized declaration or metadata entry is a coverage signal: the audit does not check that it is true, that a transcription is accurate or that missing text is absent.

`media-transcription-review` checks image and PDF media. A note on the media or one of its citations covers it when its first 400 characters declare it checked with one of these phrases and either its type contains `transcript` or is `Source text`, or those characters mention `transcri`:

- `verified transcription`, optionally with any of `source`, `selected`, `excerpt`, `relevant`, `partial` and `field` between the words;
- `visually`, `manually` or `independently` followed by `checked`, `inspected`, `rechecked` or `reinspected`;
- `original` followed within 60 characters, without a period or line break, by `inspected` or `reinspected`, optionally after `visually`, `independently` or `manually`;
- `checked against` or `rechecked against`, optionally followed by `the` or `its`, then `original`, `scan`, `image`, `visible` or `rendered`;
- note text beginning `Checked relevant original text`, or beginning `Verified text extraction` with `checked in reading order` within the next 300 characters of the same line.

A phrase does not count when the text from the start of the note through the phrase contains `no`, `not`, `never`, `unchecked`, `unverified`, `need`, `needs`, `require`, `requires`, `next`, `should`, `must`, `attach`, `create`, `obtain`, `please`, `missing` or `will`, `would`, `may`, `might`, `can`, `could` or `to` followed by `be`.

`media-metadata-review` reads these media attributes, comparing names without case or repeated spaces; `media upload`, `media edit` and `audit repair` write them:

- date: a native media date or `Date qualification`;
- original filename: `Original filename`;
- provenance: `Provenance`, or an `Original URL` on the media, a linked citation or a source owning the media;
- `Represented record date` is reported with the finding as context, not as the media's own date.

It also accepts wording in the media title, notes on the media and notes on its citations; notes on a source owning the media count for provenance only:

- date: a line beginning `Date qualification:` with a value, `Date` or `Year` (optionally with a colon) followed by an unknown word (`unknown`, `uncertain`, `unspecified`, `unconfirmed` or `not` followed by `known`, `stated`, `supplied`, `shown`, `visible` or `printed`), or `unknown`, `uncertain` or `unspecified` followed by `date` or `year`; anywhere, `undated`, `media`, `image`, `scan`, `photograph`, `copy`, `creation` or `document` followed by `date` or `year` and within 45 characters an unknown word, `date of` or `year of` followed by `this` or `the`, one of those words other than `creation` and within 45 characters `unknown` or `not known`, `not stated` or `not supplied`, or `no date` or `no year` followed within 100 characters by `shown`, `visible`, `printed` or `stated`;
- original filename: in notes, a line beginning `Original file:`, `Original filename:`, `Original file name:`, `Saved original:`, `Saved original image:`, `Saved original file:`, `Saved image:`, `Filename:` or `File name:` with a value; in notes or the title, `filename` or `file name` followed within 25 characters by `unknown`, `not known`, `not supplied`, `not retained` or `unspecified`;
- provenance: in the title, notes or a source's publication information, a line beginning `Provenance:`, `Retrieval provenance:` or `Origin:`, or `supplied`, `provided`, `donated` or `private` followed within 45 characters by `original`, `scan`, `photograph`, `screenshot`, `image`, `file` or `copy`, or one of those words followed within 45 characters by `supplied`, `provided` or `donated`; in notes or a source's publication information, also a specific locator or URL; in a linked citation's page or a source's title, a specific locator.

A specific locator is `page`, `p.`, `folio`, `fol.`, `entry`, `act`, `image`, `reel` or `sheet` followed by a value containing a digit, or `call number`, `call no.`, `call #`, `shelfmark`, `archive reference` or `archive ref.` followed by any value; the values `unknown`, `unspecified`, `not`, `missing`, `none`, `unavailable` and `collection` never count, nor does a generic citation page as below. A URL, including an `Original URL` attribute, counts when it has a path or query and its path does not contain `search/collections`, the form of Ancestry collection search pages.

`citation-locator-generic` flags a citation page that equals its source's title or author, or that matches one of two known Ancestry collection citation strings: a page beginning `RootsWeb;` and ending `Baptismal Register`, as in `RootsWeb; Ontario, Canada; Wesleyan Methodist Baptismal Register`, or beginning `Institut Généalogique Drouin;` and containing `Drouin Collection; Author:`. `citation-duplicate` and `citations merge-duplicates` never compare citations with such pages, and `note-duplicate` does not treat such a page as a shared locator.

`citation-image-reference` treats a URL in a citation's page, its source's publication information, their notes or their `Original URL` attributes as an image when its path or its `fileName`, `filename` or `file` query value ends in `.pdf`, `.jpg`, `.jpeg`, `.png`, `.tif`, `.tiff`, `.gif` or `.webp`, or when it is a newspapers.com `/image/NUMBER` page.

`note-import-date` flags a note whose whole text is `Original date: ` followed by the collection's date, such as a RootsMagic Date column value `D.+18281123..+00000000..`, a GEDCOM date or a Gramps XML date element. Collection imports write this line when the native date cannot hold the original value. The relation `duplicates_owner_date` requires a plain, public, untagged General note. Every backlink must be an event or citation holding the note once in its direct note list, with a structured date matching the decoded date's precision, qualifiers and calendar. The remaining relations identify exceptions for review. `notes delete --findings @FILE` rechecks eligibility and links for the chosen findings.

## Media

`media download` saves the unchanged original for preservation and byte checks. `media preview`, `thumbnail` and `crop` download server renditions, which the pinned API returns as AVIF; add `--image-format png` or `jpeg` for a locally converted copy.

`backup DIR` saves the tree as Gramps XML with its media archive. `backup media DIR` mirrors every original into a plain directory, skipping verified unchanged files. Use `--prune` to remove stale files and point a versioning backup tool at that directory.

## Reviewed collection imports

Keep exports, media, bundles and plans in a private directory outside the source checkout. `collection` reads RootsMagic `.rmtree`, Gramps XML and GEDCOM files offline; `--media-root` resolves and hashes their originals.

```sh
grmps collection people tree.rmtree --search Example --all
grmps collection extract tree.rmtree --person person:123 --ancestors 2 --media-root tree_media --output branch.json
grmps import match branch.json --output matches.json
# Review identity actions and conversion warnings before saving the plan.
grmps import prepare branch.json --mapping matches.json --dry-run
grmps import prepare branch.json --mapping matches.json --output plan.json
grmps backup ~/gramps-backups
grmps reconcile check plan.json && grmps reconcile apply plan.json --progress
```

Matching proposes candidates; resolve each identity to `existing` with a reference, `create` or `omit`, reviewing dates and relatives before approving one. Boundary people must be reused or omitted. Preparation refuses to save a plan until every review is acknowledged: exact keys with `--accept-change`, conversion limits with `--accept-omission`, guarded link corrections with `--correct-link`, and competing primary facts with `primary_events` in the mapping. A bare review code accepts a whole displayed group only with `--expect` from the current preview.

### Review one family and its originals

Start with `grmps import review tree.rmtree --compare-live` for the whole export. To work on a single family, use its live Gramps ID. The review intersects family memberships using full Ancestry IDs. Inspect conflicting roles, duplicate suggestions and evidence before choosing any source people. The selection counts describe extracted records. Only the preparation preview determines writes and uploads.

```sh
grmps import family-review tree.rmtree --family F0001 --include-children
grmps import family-review tree.rmtree --family F0001 --include-children --person person:42 --media-root tree_media --output child.json
grmps import evidence child.json --compare-live
grmps import match child.json --output child-matches.json
```

File names, image IDs and Gramps checksums suggest candidates. The live comparison streams candidate files to compare size and SHA-256 against the bundle. Inspect conflicting IDs and multiple matches. A register page can cover several unrelated entries, so check the owner, locator and transcript for each entry before using any proposed media choice with `import prepare --choices`.

Add `--timings` to `reconcile apply` to collect one JSON summary on standard error. Compare creation groups, request times and workflow phases across similar batches. Request times may overlap and phases can nest. After application, run `grmps reconcile verify plan.json --evidence` before further edits. A later change to a stored record can cause a difference. Historical upload receipts establish what was checked during application. Use `--rehash` for a fresh comparison of uploaded bytes.

### Capture Ancestry evidence before TreeShare

While the original image is open, save a JSON object with its stable image ID, original URL, a precise citation locator, the document date and the reading. Save one object per file in a private directory. Use a SHA-256 when identifying a file by its exact original bytes. If both fields are supplied, both must match the exported original. Include separate readings in one capture when the same scan covers several relevant entries.

```json
{
  "image_id": "example_register_0042",
  "locator": "Example parish, 1880, p. 42, item 2, baptism of Alice Example",
  "title": "Alice Example baptism, Example parish, 14 March 1880",
  "date": "1880-03-14",
  "provenance": "Digital image of the parish register, archive copy.",
  "original_url": "https://example.invalid/image/example_register_0042",
  "transcript": "Item 2 only. Other entries are omitted. [Reading of the complete entry.]"
}
```

Once the selection has been extracted, run the offline inventory and inspect its matched captures, citation owners and resolved originals. Captures outside the selection are listed by identifier and title. Their readings stay in their original files.

```sh
grmps import evidence branch.json --capture-dir captures --save evidence-inventory.json
grmps import evidence branch.json --capture-dir captures --jq .draft --save evidence-draft.json
```

Desktop clients can [capture and prepare evidence through MCP](mcp-files.md#capture-evidence-for-a-later-import). Review the draft before preparing the import. The inventory identifies the source references for cited acts, and proposes a citation locator only when the scan has a single citation or one exact TreeShare citation key. When a scan supports distinct entries or the same entry has multiple image copies, specify the reviewed citation group yourself. Check the reading against the original and edit the draft as needed. The resulting JSON can be used with `import prepare --evidence`.

### Reviewed citations and media

Citations that repeat one exactly (same mapping choice, source, page, text, fields, date, privacy, files and links, differing only in native IDs and the facts citing them) share one citation without review, as RootsMagic TreeShare stores one copy of an Ancestry citation per fact. The dry run lists each repeat under `citation_aliases`.

Pass `--evidence @evidence.json` to both the preparation dry run and the command that saves the plan. Copy `bundle_sha256` from the mapping. The review file supplies citation locators and checked media details for that exact bundle. List source citations under `same_document` after confirming that they refer to the same act or entry. The plan gives the group one citation, attaches it to all its owners and preserves distinct source notes and media references. The group must have compatible source, date, confidence and privacy fields. Use source references from the bundle as keys and include the complete checked transcript when the image contains text.

```json
{
  "bundle_sha256": "<copy from matches.json>",
  "citations": {
    "citation:30": {
      "page": "Example parish, baptism of Alice Example, 14 March 1880, p. 42",
      "original_url": "https://example.invalid/register/42",
      "same_document": ["citation:31"]
    }
  },
  "media": {
    "media:40": {
      "title": "Baptism of Alice Example, Example parish, 14 March 1880, p. 42",
      "date": "1880-03-14",
      "provenance": "Scan of the parish register from the supplied export.",
      "original_url": "https://example.invalid/register/42",
      "transcript": "Checked against the original. Full entry: Alice Example was baptized on 14 March 1880."
    }
  }
}
```

Use a readable date or an explicit text qualification such as `text:Photograph date unknown`. The import retains the original filename and uses the bundle’s checksums to verify uploads. A reviewed group of existing citations must already resolve to the same Gramps citation. Give that group only `same_document` and use dedicated edit commands to revise existing citation or media metadata.

Through MCP, configure the file folder and use `gramps_write` to save the selection, mapping and plan in it. `import match --result record` returns the candidates; supply reviewed decisions to `import prepare --choices` as an object keyed by source reference, for example `{"person:123":{"action":"existing","ref":"I0042"}}`. Run `reconcile check` with `gramps_read`. Use `gramps_reviewed_write` to preview `reconcile apply` and pass its `review_hash` as `expect` to apply. Preview again after an interruption to review the remaining work. Whole-file import and manual upload recovery use the terminal CLI.

Imports only add or preserve: existing facts, primary selections and uploaded bytes survive, differing details become evidence notes and source absence never deletes anything. Imports record external ID attributes, such as `Ancestry ID`, so later exports can reuse reviewed identities; add one during research with `people edit I0001 --external-id https://www.wikitree.com/wiki/Example-123` (`grmps help external-ids` lists the sites).

A fully applied plan is the mapping for the next export of the same collection. Compare an updated selection before preparing it; comparison separates source changes from edits made in Gramps since the import:

```sh
grmps import diff next-branch.json --mapping applied-plan.json
grmps import match next-branch.json --mapping applied-plan.json --output next-matches.json
grmps import prepare next-branch.json --mapping next-matches.json --dry-run
```

`reconcile prepare` builds a plan from hand-written operations instead ([format](design.md#reconciliation-operations)). `reconcile prepare` and `import prepare` save the write limits in the plan (`grmps help reconcile apply`). `--staging-dir` moves media staging elsewhere.

Resume an interrupted plan by running `reconcile apply` on the same file; it continues from its saved progress and never repeats an uncertain write. `reconcile check` audits the plan against live records without writing, and `reconcile status` reads its progress and who holds the write lock offline. An interrupted merge remains pending until apply verifies the survivor, removal and reviewed backlinks. If check reports it as uncertain, inspect the named records and `history list`. An upload whose response lost its handle needs `reconcile recover-media` with the record you identified on the server.

`import file` instead adds a whole file through the server importer, with no matching: in a non-empty tree the importer assigns new handles and IDs. Review it with `--dry-run`, apply with `--expect` and recover with `receipt verify`. `tree restore` resets a tree to a Gramps XML backup.
