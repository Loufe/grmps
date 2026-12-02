---
name: setup
description: Connect the Gramps Web plugin on the local computer through browser sign-in.
---

Call the bundled server's `gramps_setup` tool and show its link as **Set up Gramps Web**. Ask the user to open it in their browser and return when the page says **Connected**. The browser form handles credentials and the optional **Folder for files** setting.

After the user confirms sign-in, run `status` through the bundled server's `gramps_read` tool and report the connection result. If the link has expired, call `gramps_setup` again. If the setup tool is unavailable, report that browser sign-in is unavailable in the current session.
