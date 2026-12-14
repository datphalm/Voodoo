# Scope and rollback

Use `voodoo` only for development, accessibility, instrumentation, and QA on software and data you own or have permission to test. Follow the target application's terms and organizational policies. Prefer `--isolated` profiles, disposable test accounts, and backed-up data.

## Rollback boundaries

- Normal `voodoo undo` and crash-recovery `voodoo undo --recover` replay tracked HMAC/CRC32 WAL receipts in reverse order across CDP patches, graph writes, shader passes, DWM overlays/thumbnails, UIA control values/selections, scoped WASAPI audio states, `fsclip` file/clipboard edits, and owned Sidecar/driver resources while the target remains reachable and unchanged.
- Rollback refuses to overwrite concurrent external edits (`state changed since mutation`), closed windows, replaced process identities, or vanished driver endpoints. Review reported errors before resuming.
- `voodoo` cannot recall delivered network or chat messages, undo external server side effects, or reverse arbitrary script/input/driver actions outside tracked reversible receipts.
- Legacy ASAR patches keep `.orig.bak` backups; retain them until restoration is verified. User-created profiles, trace files, replay tapes, reports, and cached packages remain on disk after `undo`.
