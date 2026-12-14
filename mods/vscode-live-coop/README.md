# VS Code Live Co-op

From a Windows checkout with stock Microsoft VS Code desktop and PowerShell 5.1 or later, run

```powershell
powershell -NoProfile -File .\scripts\demos\demo-vscode-coop.ps1
```

The launcher uses the repository's `voodoo.exe`, building it with Go if absent. Specify `-Code` or `-Voodoo` for an explicit executable path. Keep the console open. Arrange the two new windows side by side, wait for **Live** in both, and type in either scratchpad. Each shows the other peer’s caret. Copy anything you want to keep before the two-minute timer runs out. Use `-Seconds 300` for five minutes.

Only the scratchpads are shared. This demo never reads, syncs or saves the underlying editor documents. Each window uses a disposable user-data directory and extension directory with extensions disabled. Keep personal files out of both windows. The launcher runs two local Sidecars and connects each to the same authenticated loopback relay. A room token goes to the joining CLI through its environment. No extension, cloud login or incoming network access is required.

Close a demo window or press Ctrl+C in the launching console to end early. The launcher runs `voodoo undo --mod vscode-live-coop --app code --isolated` and then `voodoo undo` inside the private data directories, closes the demo windows and removes their temporary data. A separate shell's default undo operates on a different data directory. If the launcher reports a cleanup error, close any remaining demo windows and check the printed directory.

The two peers order concurrent inserts using Lamport clocks and keep deleted anchors for edits and cursor positions. The scratchpad is limited to 4,096 UTF-16 code units and 32,768 retained nodes, including deletions. Connection loss, an unexpected peer or an invalid edit freezes the pad so its contents can be copied. There is no reconnect or persistent history.

## Checks

```powershell
node --test scripts/demos/desktop.test.mjs
powershell -NoProfile -File .\scripts\demos\demo-vscode-coop.ps1 -Verify
```

The first command exercises concurrent edits, Unicode, composition, malformed frames and cleanup in fixtures. The second opens two real Code windows, checks both live indicators through the graph, undoes the mods, verifies both indicators disappear and closes the windows.
