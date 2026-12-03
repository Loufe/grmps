# Files for assistants

What an assistant connected through `grmps mcp` can do with local files, what belongs to the assistant's own file tools, and the limits that follow. [How a tool call flows](architecture.md#how-a-tool-call-flows) describes how the folder is enforced.

## The folder

The user sets one folder: `GRAMPS_FOLDER` in the server entry, or the bundled plugin's **Folder for files** setting. Every path a tool call names is relative to it and must stay inside it. Without a folder, commands that name a path are hidden and explain how to set one, and output longer than a result returns is cut with nowhere to save the rest.

## What grmps does with files

grmps reads and saves a file only as part of a command on the tree:

- Media moves between the folder and the server: `media upload`, `replace`, `verify`, `download`, `crop`, `preview` and `thumbnail`.
- Saved output: `--save`, `backup`, `export` and `report`.
- Input: `@FILE` values, `collection` reads of RootsMagic, GEDCOM and Gramps XML files with their media, and the bundles, mappings and plans that `import` and `reconcile` save and read.

A saved file never replaces an existing one, and grmps never removes a local file.

## What the assistant's own tools do

Listing, viewing, renaming, moving, converting, editing and deleting files in the folder belong to the assistant's own file access: the shell and file tools of a terminal or coding assistant, or, in a chat app such as Claude Desktop, a file-system MCP server pointed at the same folder. Give grmps and those tools the same directory.

## Evidence from websites and chats

- **Websites:** the browser that holds the user's login downloads the file into the folder; `media upload --original-url` records where it came from. grmps fetches no URLs.
- **Images pasted into a chat:** the assistant sees them but cannot pass their bytes to a tool. Save the image into the folder first.

## Reading documents

- **Tree media:** `gramps_image` shows a media record's image, or a percentage region of it, at up to 1568 pixels on the longest side; regions read a large page at full resolution.
- **Local files before upload:** the assistant's own file tools show them. Otherwise upload first, then read the media and finish its metadata.
- **PDFs and videos:** the server's conversion renders only the first page or frame, so `gramps_image` and `media preview` show nothing after it. Save each later page as an image in the folder and upload it as its own media.

## Decided against

- **Paths anywhere.** The assistant is not at this machine, so any path it named would be one on the computer running grmps. It reaches only the folder the user sets, through any directory junction the user placed there, and never removes local files, as `backup media --prune` does.
- **File management in grmps.** Listing alone is useless: whatever the assistant finds, it then needs to view, rename, convert or remove, which is the assistant's own file tools' job. A partial file manager would duplicate them and still send the assistant back to them.
- **Downloading URLs.** The record sites that matter serve images only to the browser session that signed in, so a download by grmps would reach public files alone, and a download made on an assistant's behalf could reach the user's local network, the Gramps server included.
- **Rendering PDF pages locally.** It needs a PDF renderer that the single self-contained binary does not include; the page workaround above needs none.
