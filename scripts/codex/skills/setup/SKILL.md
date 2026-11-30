---
name: setup
description: Sign in to Gramps Web on Windows and check the bundled grmps connection.
---

Run this setup on a local Windows x64 computer. The user's Gramps Web password belongs in the local sign-in window. Never ask for the password in chat or read the saved login file.

1. Find `bin/grmps-codex.exe` in this skill's installed plugin directory, two levels above the directory containing this file. Open it in a separate, visible Windows console with PowerShell `Start-Process -FilePath` using the absolute executable path. Open it as the signed-in Windows desktop user. If the shell is sandboxed, use the app's approval flow to open the window. If you cannot open it as that user, show the executable's location so they can open it in File Explorer.
2. Tell the user to enter their Gramps Web address, username, and password in that window. When the sign-in completes, they can press Enter to close it.
3. Once the user confirms sign-in, use the bundled grmps MCP server's read tool to run `status`. Report whether it connected. If it fails, report the specific error and let the user retry sign-in with this setup.
