# Live API Bridge

Give a local QA client one editable status in a Chromium tab and read-only window details from the same browser process. The status starts at **Ready**. The client can see native window names, bounds and handles, so use a dedicated test profile.

From the repository root, select a visible page in an isolated browser. Replace `My QA page` with a unique part of its title or URL.

```powershell
.\voodoo.exe apply mods/live-api-bridge chrome --isolated --tab "My QA page"
pwsh -NoProfile -File .\mods\live-api-bridge\check.ps1
.\voodoo.exe undo live-api-bridge --app chrome --isolated
```

The check reads the bearer credential directly from the CLI, tests access limits, updates the status through `POST /actions/invoke`, waits for `workspace.status.changed` on `/events` and restores the previous text. The notification contains only the provider and cell name. Read the new value with `POST /state/read`. Undo removes the status, detaches UI Automation and closes the gateway.

To use Edge or Brave, change the app ID in both CLI commands and pass `-App edge` or `-App brave` to the check. Use a session without an existing UI Automation provider or Expose gateway.
