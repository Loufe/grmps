package cli

import (
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/identity"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

// writeHelpFooter ends the help of every write command, pointing to the
// shared description of results, limits and recovery.
const writeHelpFooter = `Use "grmps help writes" for results, limits and recovery.`
const mcpWriteHelpFooter = `Use gramps_help with command ["assistant"] for MCP previews and approvals, or ["writes"] for results, limits and recovery.`

var writesTopic = fmt.Sprintf(`A write prints its outcome, the affected records or settings, whether each was verified and, after a failure, recovery steps, then the command's own summary under result. The outcome is created, updated, deleted, merged, unchanged, started, partial or uncertain; each affected entry has its own outcome and verified flag.

  grmps sources create --title 'Baptisms 1870-1890' --jq .result.handle -r

Record writes (create, edit, attach, delete, merge, media upload and reconcile apply) report each record as the server's committed transaction stored it, including side effects such as family links, without reading it back, except merges: their response is empty, so they read back the survivor and every record whose references they moved. history list shows these transactions. history undo reports its transaction the same way once its job finishes. Users, trees, server settings, bookmarks, filters, name groups, researcher details and tokens are not tree records: their writes are verified against the stored setting, from the server's response or a fresh read, and leave no transaction. Imports, restores, sync, media archive imports and tree repair or migrate run as server jobs: they report started until the job finishes and the data is verified, and all but tree maintenance keep a private --receipt for receipt show and receipt verify. api reports the server's response without verifying it.

--result diff adds diff, the changed fields, before result, with lists and dates as whole values: additions omit from, removals omit to and explicit nulls stay null; diff_complete is false when the list may be incomplete. A record that several requests changed is affected once, with every field they changed; a batch's diff keeps an entry for each request, in order. --result record prints the stored record or the server's response alone, without the outcome.

--dry-run previews a write without sending it and prints only the preview. A dry run names each new record created:N, N its step's position; the handle and Gramps ID are assigned when the write runs, except in a saved reconcile plan, which keeps the handles apply uses. Deletions, merges, administration, imports and other reviewed writes also require --expect with the preview's review_hash, and send nothing if anything previewed has changed. An optional --expect still refuses a changed review.

  grmps sources merge S0001 S0002 --dry-run
  grmps sources merge S0001 S0002 --expect REVIEW_HASH --accept-discard title

Writes from this machine wait for one local lock shared by every account under the same configuration directory (--lock-timeout). Other clients are outside it: an update is refused as stale_review when another client changed the record after grmps read it.

--max-record-changes N (or GRAMPS_MAX_RECORD_CHANGES) refuses a write before it starts when it may change more than N records; --max-image-uploads N (or GRAMPS_MAX_IMAGE_UPLOADS) does the same for the image uploads of a saved plan, and 0 means no limit. Each record a request may change counts once, including reciprocal links and every person whose birth or death selection an event-type edit may change; a later request changing it counts again. Not counted: %s. Other clients can still edit between the check and a request.

A failure after a write starts reports what was confirmed, what is uncertain and how to recover, with the failure's own details under details; --error-format json puts the same report on stderr, never filtered by --jq. Never repeat an uncertain write blindly: inspect the reported records and history list first. A server job that may still be running leaves a fence that blocks later writes; inspect it with tree pending status, then finish it with receipt verify or release it with tree pending release.

Exit codes (error.code with --error-format json):
  0    success
  1    other command, transport or output failure; false or null with --jq-exit-status
  2    invalid_input: usage or input error, including HTTP 400 and 422
  3    conflict (HTTP 409 or 412, a lock wait that timed out, records changed while being read), ambiguous, stale_review or pending_mutation
  4    no jq result with --jq-exit-status
  5    unauthenticated or forbidden: login, saved session or account permission
  6    partial or uncertain write; takes precedence over later failures
  7    other command failure with --jq-exit-status
  130  interrupted by SIGINT or SIGTERM, unless a write became partial or uncertain; a second signal exits at once

A write can complete before formatting or jq fails, so inspect its outcome before repeating it.`, strings.Join(write.Exemptions(), "; "))

const outputTopic = `--format auto (the default) prints readable text on a terminal and JSON otherwise, so pipes, redirection and --save receive JSON; --pretty, --jq, -r and -e also select JSON. Each report has a readable text view. Lists use tables and show how to get more when incomplete. Dates, genders, event roles and history actions use readable names. Record fields use their Gramps titles, counting list items from 1, so event_ref_list[2].citation_list[0] reads Event references 3 › Citations 1, and messages such as errors and merge blockers name fields this way in every format. JSON data keeps native field names, handles and bookkeeping. Writes report their outcome and any warnings or recovery instructions. Dry runs show the preview, any review hash and the apply command. Text keeps query and raw API responses, field selections, --result record, --result diff and composite jq results as indented JSON. Scalar jq results print as readable text.

--result summary (the default) prints each command's usual view, including write outcomes. record prints full records or the server's response instead, for a write the stored record; diff adds a write's changed fields (see grmps help writes).

Results reuse a few shapes. A record reference is {type, handle, gramps_id}, without gramps_id for a record that has none, such as a tag. A listing is {records, count, total, complete}: total is null when unknown and complete is false when records may be missing. A diff entry is a record reference with action and changes, each change a {field, from, to}. A dry run begins with {dry_run, review_hash}, and can_apply when the plan may be refused.

--jq FILTER applies a jq expression to JSON output and prints one value per result. With --jq, -r prints strings without quotes and -e exits 0 for a truthy last value, 1 for false or null and 4 for no result after a successful command. A command or output failure takes precedence (see grmps help writes for exit codes). A reader such as head can close stdout early with exit 0 when no other failure or write outcome needs reporting.

--save FILE writes standard output, after --format and --jq, to a new owner-only file and prints a {saved, bytes, sha256} receipt instead. The destination is checked before any request and never overwritten. Commands with their own --output flag still write their payload there.

When one page does not hold every result, lists report the range and the next --page on stderr. --progress reports workflow stages and --verbose adds request timings and counts on stderr, without credentials or bodies.

  grmps people list --all --jq '.records[].gramps_id' -r
  grmps people get I0001 --result record --save person.json`

var inputTopic = fmt.Sprintf(`A record reference is a Gramps ID such as I0001 or a handle; a value shaped like a handle (16 to 32 lowercase hexadecimal characters) is read as a handle. Prefix id: or handle: to choose, and use name:NAME for a tag. Links to other records take TYPE:REF, such as person:I0001.

Values that accept @FILE read a regular file and @- reads standard input; named pipes and devices are refused. JSON values, request bodies, plans and other input read into memory are limited to %d MiB, and larger input is refused rather than truncated.

Reference arguments given as @FILE or @- list references separated by whitespace or newlines; a token starting with # comments out the rest of its line. Records keep input order, including repeated references.

  grmps people get I0001 handle:6b1e0f3a9c2d4e5f
  grmps people get @people.txt
  grmps notes edit N0001 --input @note.json`, fileinput.MaxBufferedInputBytes>>20)

var externalIDsTopic = `An external ID names a person's profile on another site. Gramps stores it as an attribute of the person, such as WikiTree ID. Give people edit --external-id the profile's URL or SITE:ID. The sites, their attributes and ID formats are:

  ` + strings.Join(identity.SiteSummaries(), "\n  ") + `

Links to historical records, searches, family pages and images name evidence, so they are refused here; cite them instead. A URL is only parsed, never visited.

A person has one ID per site, or one per tree on Ancestry, Geneanet and MyHeritage, and an ID belongs to one person. A conflicting ID stops an edit or a merge. Import matching reuses a person who already has an imported ID. Sites can merge or rename profiles, so an old ID may lead to a new one.

  grmps people edit I0001 --external-id https://www.wikitree.com/wiki/Example-123
  grmps people edit I0001 --external-id familysearch:TEST-123`

// assistantTopic is also what grmps mcp sends an assistant when it connects.
const assistantTopic = `An assistant connected through grmps mcp works on the tree with tools that each run one grmps command, given as its words without grmps. A command's help, from gramps_help, is its reference; read it before first using a command. Help is written for a terminal: the tree, receipt, server-job and auth commands it mentions do not exist here.

@FILE, --save and path flags and arguments name files only in the folder the user set for grmps, as paths relative to it. If a tool refuses access because no folder is set, follow its setup instructions, or give text values inline or through a write tool's input with @-. With a folder configured, collection reads a RootsMagic, GEDCOM or Gramps XML file, media upload adds a picture, and backup, export and --save keep what is too long to print. A command that saves a file runs through gramps_write.

Records are named by Gramps ID, such as I0001 for a person or S0001 for a source, and links by TYPE:ID, such as person:I0001 (see grmps help input). Find records with gramps_search, then read them with gramps_show, whose views name linked records by Gramps ID, or gramps_review for people.

The shortcut tools print readable text. Other reads print JSON, which --jq filters, while --format text prints the readable view (see grmps help output). Ask for only what you need: --keys selects get and list fields, --limit and --page-size bound lists, --sections narrows show views and --jq extracts values. Large replies can be truncated. Use --save with gramps_write to keep a full result in a file. The command deadline defaults to two minutes. For a long read, adjust --deadline, for example --deadline 10m.

Preview every write with dry_run and check what it would change. Send dependent writes one at a time, checking each outcome before sending the next. Deletions, merges and other reviewed writes go through gramps_reviewed_write. It previews on the first call. To apply, set the tool's expect field to the preview's review_hash and leave --expect out of the command arguments. history undo reverses a recorded change, including deleting records it created, so preview it with dry_run and ask the user before applying it. A write is refused when it may change more records than the user's limit; make a smaller change or ask the user. Never repeat a write that failed or is uncertain before inspecting the records it names and history list (see grmps help writes).

For a deferred Ancestry or FamilySearch lookup, use gramps_read with tasks list --all and the relevant --subject flags, then tasks show to check matching descriptions. Use gramps_write with tasks edit to extend a matching open task or tasks create to add a new one. Include the site, exact record or bounded search, and the evidence to check. Retrieve originals in a browser or site tool signed in to that service.

While viewing an original, use import capture-evidence with gramps_write to save a local capture. After extracting the bundle, import evidence binds those captures to the exported images and drafts the evidence file for review.

For a selective import, use collection extract, import match and import prepare to save the bundle, mapping and plan. Give reviewed match decisions to import prepare --choices. Run reconcile check, then use gramps_reviewed_write for reconcile apply. Keep the source media and saved files inside the configured folder.

If a call reports a missing or expired login, stop and tell the user, who alone can sign in; when a gramps_setup tool is offered, give them the sign-in link it returns.

To add a record you found, work from the source down: find the source with search or sources list, or create it; cite it; create the event with that citation, linked to the person; for parents not yet in the tree, create each person, then their family.

  grmps sources create --title 'Baptisms 1870-1890'
  grmps citations create --source S0001 --page 'entry 12'
  grmps events create --type Birth --date 1880-03-14 --add citation_list=C0001 --to person:I0001
  grmps families create --father I0002 --mother I0003 --child I0001`

// helpTopics are commands with neither a run function nor subcommands, which
// Cobra lists as additional help topics for grmps help NAME.
func helpTopics() []*cobra.Command {
	return []*cobra.Command{
		{
			Use:   "writes",
			Short: "How writes report results, previews, limits, failures and exit codes",
			Long:  writesTopic,
		},
		{
			Use:   "output",
			Short: "Output formats, result modes, jq filters and saved output",
			Long:  outputTopic,
		},
		{
			Use:   "input",
			Short: "Record references, @FILE and @- input, and input size limits",
			Long:  inputTopic,
		},
		{
			Use:   "external-ids",
			Short: "Supported sites and formats for a person's external profile IDs",
			Long:  externalIDsTopic,
		},
		{
			Use:   "assistant",
			Short: "Orientation for an AI assistant working through grmps mcp",
			Long:  assistantTopic,
		},
	}
}
