# Files for assistants

What an assistant connected through `grmps mcp` can do with local files, what belongs to the assistant's own file tools, and the limits that follow. [How a tool call flows](architecture.md#how-a-tool-call-flows) describes how the folder is enforced.

## The folder

The user sets one folder: `GRAMPS_FOLDER` in the server entry, the Claude Desktop extension's **Folder for files** setting, or the same field on the Codex plugin's browser setup page. Every path a tool call names is relative to it and must stay inside it. Without a folder, commands that name a path, such as `media upload` and `collection`, are left out of the command list and explain how to set one when called; an assistant that reports them unknown or unavailable has no folder.

## Command scope and limits

| Area | MCP workflow |
| --- | --- |
| Commands and credentials | Use `gramps_help` to list the available commands. Each call uses the server and account configured for that MCP server. Use the terminal CLI for account administration, raw API access, whole-tree restore and synchronization. |
| Files | Paths stay inside **Folder for files**. Use `gramps_write` to create local files such as saved reports, backups and evidence drafts. |
| Preview and approval | Set `dry_run` on `gramps_write` to preview a write. `gramps_reviewed_write` previews by default. To apply, put the preview's `review_hash` in the tool's `expect` field. Leave `--expect` out of that tool's command arguments and keep any `--dry-run` argument consistent with the tool fields. |
| Import plans | MCP can prepare and apply selective collection import plans without plan-level merges. Use the CLI to prepare a general reconciliation plan or repair an interrupted upload. Standalone reviewed merges use `gramps_reviewed_write`. |
| Write limits | A call defaults to 25 record changes. Configure `GRAMPS_MAX_RECORD_CHANGES` and, for image uploads in a plan, `GRAMPS_MAX_IMAGE_UPLOADS` in the server environment. |
| Waits | The command deadline defaults to two minutes and the lock wait to ten seconds. For a long read, adjust `--deadline` in the command arguments. The desktop client can also cancel its call. |

## Why grmps opens the files

The assistant sends a path and grmps reads or writes the file directly in the configured folder. This preserves the original bytes of images, databases, archives and saved JSON without spending the assistant's context on the file.

A tool reply includes up to 50,000 bytes of command text across output and diagnostics, plus truncation notices and the exit status when a command fails. Successful calls give their result priority. Failed calls give diagnostics priority so the assistant can see recovery details. Save large results with `--save` or use `--jq`, `--keys` or a limit to return a smaller view. For a truncated write result, inspect its recovery details and `history list` before retrying. [Write recovery and server logs](design.md#recovery)

## What grmps does with files

grmps reads and saves a file only as part of a command on the tree:

- Media moves between the folder and the server: `media upload`, `replace`, `verify`, `download`, `crop`, `preview` and `thumbnail`.
- Saved output: `--save`, `backup`, `export` and `report`. A result too long to return goes to a file with `--save`, which reports its size and SHA-256; the assistant then reads what it needs with its own tools, or asks grmps for less with `--keys`, `--jq` or `--limit`.
- Input: `@FILE` values, `collection` reads of RootsMagic, GEDCOM and Gramps XML files with their media, and the bundles, mappings and plans that `import` and `reconcile` save and read. A selective import runs entirely inside the folder, its media included; a whole-file import through a Gramps importer and the reconcile recovery commands run only from a terminal.

A saved file never replaces an existing one, and grmps never removes a local file.

## What the assistant's own tools do

Listing, viewing, renaming, moving, converting, editing and deleting files in the folder belong to the assistant's own file access: the shell and file tools of a terminal or coding assistant, or, in a chat app such as Claude Desktop, a file-system MCP server pointed at the same folder. Give grmps and those tools the same directory.

## Evidence from websites and chats

- **Websites:** the browser that holds the user's login downloads the file into the folder; `media upload --original-url` records where it came from. grmps fetches no URLs.
- **Images pasted into a chat:** the assistant sees them but cannot pass their bytes to a tool. Save the image into the folder first.

## Capture evidence for a later import

When the original is open in Ancestry, call `gramps_write` with `args` set to `["import", "capture-evidence", "--input", "@-", "--save", "captures/example.json"]`. Pass one [captured-image JSON object](usage.md#capture-ancestry-evidence-before-treeshare) as the tool’s `input` string. Save into an existing directory inside the configured folder. The command validates the capture and saves it without connecting to the tree.

After extracting a bundle, use `gramps_write` with `["import", "evidence", "branch.json", "--capture-dir", "captures", "--jq", ".draft", "--save", "evidence-draft.json"]`. The tool returns the saved path, size and checksum. To inspect one image and its citation owners, call `gramps_read` with the same bundle and capture directory and `--jq '.images[] | select(.ref == "media:40")'`. A bulk inventory can be saved as a file. Check the transcriptions and citation groups before passing the reviewed file to `import prepare` with `--evidence @evidence.json`. Apply the resulting plan through `gramps_reviewed_write`.

## Reading documents

- **Tree media:** `gramps_image` shows a media record's image, or a percentage region of it, at up to 1568 pixels on the longest side; regions read a large page at full resolution.
- **Local files before upload:** the assistant's own file tools show them. Otherwise upload first, then read the media and finish its metadata.
- **PDFs and videos:** the server's conversion renders only the first page or frame, so `gramps_image` and `media preview` show nothing after it. Save each later page as an image in the folder and upload it as its own media.

## Decided against

- **Paths anywhere.** The assistant is not at this machine, so any path it named would be one on the computer running grmps. It reaches only the folder the user sets, through any directory junction the user placed there, and never removes local files, as `backup media --prune` does.
- **File management in grmps.** Listing alone is useless: whatever the assistant finds, it then needs to view, rename, convert or remove, which is the assistant's own file tools' job. A partial file manager would duplicate them and still send the assistant back to them.
- **Downloading URLs.** The record sites that matter serve images only to the browser session that signed in, so a download by grmps would reach public files alone, and a download made on an assistant's behalf could reach the user's local network, the Gramps server included.
- **Rendering PDF pages locally.** It needs a PDF renderer that the single self-contained binary does not include; the page workaround above needs none.
