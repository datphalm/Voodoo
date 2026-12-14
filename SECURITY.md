# Trust boundaries

Use a dedicated test account or profile and only attach to applications you control. A mod executes in the target renderer. An MCP client can evaluate JavaScript and change a running app. A VDP driver runs with the privileges of the user who launched it. Review the executable, client and package before running them. Another process running as that same user may be able to read session files or attach a debugger.

## Sidecar and local tools

CDP, Sidecar, Studio, Expose and Replay listen on loopback. Keep their ports private. Do not forward them through a proxy or tunnel. Protect the Voodoo data directory, including `%LOCALAPPDATA%\voodoo` on Windows. It can contain credentials, cached source, profiles, snapshots and recovery records. Keep the directory under your account and check its ACLs before using it on shared machines.

Sidecar checks the numeric loopback Host, including the bound port. The CLI control endpoint requires its own bearer token and rejects browser requests. Page credentials cannot call that endpoint or stop a managed Sidecar. A page credential gives access to the Sidecar bus, rooms, state and HTTP relay across apps using that Sidecar. Treat every participating renderer and mod as trusted. Isolate unrelated projects in separate user accounts.

- Normal browser tabs do not receive the Sidecar token. Desktop clients use `X-Voodoo-Token` over HTTP. Built-in WebSocket clients offer `voodoo.v1` and `token.<page-token>` as subprotocols. The server selects only `voodoo.v1`. Native clients should use `Authorization: Bearer <page-token>`. Legacy query authentication works only on native WebSocket upgrades without browser metadata. Never copy credentials into URLs, logs or screenshots. Restart Sidecar and reinject old bundles after upgrading.
- Browser requests must match an exact origin and present the capability. Defaults include the Sidecar origin, `app://obsidian.md`, `vscode-file://vscode-app`, Discord HTTPS origins at `discord.com`, `ptb.discord.com` and `canary.discord.com`, and `file://` or `null` for local renderers and generated clone files. Many unrelated sandboxed pages share the opaque `null` origin. Origin checks alone cannot identify a page. For a trusted custom renderer set `VOODOO_SIDECAR_ORIGINS` to a comma-separated list of exact origins before starting Sidecar. Include a nondefault port where applicable. Wildcards are ignored.
- The HTTP relay can contact local APIs with your machine's network access. It blocks link-local and unspecified destinations, known local debugging ports, the Sidecar itself and cross-origin redirects. Public names cannot resolve to private or loopback addresses. Explicit local addresses still work. Keep the relay away from privileged networks.
- Studio requires a bearer token for runtime data and a single-use event socket ticket. Use the launch instructions from `studio start`. Expose accepts bearer-authenticated calls. Declare exact origins, selectors, actions and event topics. Without selectors, graph access is denied. Check the authenticated `/openapi.json` schema for available routes. `expose status --credentials` returns a live secret.

## Relay and collaboration

Relay binds to loopback by default. Off-host listeners require `--cert` and `--key`. Remote clients require `wss://` and a public destination. TLS protects data between each peer and the relay. The relay and participating peers can read shared content. Use synthetic demo documents and obtain consent before allowing edits.

Share only the six-character room code and its scoped room token with intended peers. Pass the token to `relay join` through `VOODOO_RELAY_TOKEN`. Keep the server secret private. Relay checks the HMAC-derived credential on each WebSocket handshake. Default limits include 64 KiB per frame, 120 application messages per second per peer, 32 peers per room and 64 rooms. A single source also has a handshake budget. Shared addresses may experience throttling. Rate limits and queues do not guarantee availability under sustained load.

## Packages, drivers and rollback

Schema 3 checks host-managed capabilities such as `dom`, `graph`, `bus`, `state`, `room`, `relay`, `layer`, `vdp` and `net:<host>`. Page JavaScript can still call page APIs directly. A matching lock verifies contents against supplied hashes. Verify the source of the lock separately. Review package hosts, selectors, body files and driver paths. Prefer absolute paths to known driver binaries. Grant filesystem drivers a dedicated scratch root. Keep unrelated data, links, junctions and mounted filesystems outside it.

Remote package entry downloads must stay under the HTTPS manifest directory. Cache writes and snapshot files use confined directory handles. Keep package and state directories private even when link checks are enabled. Avoid concurrent changes to installed files during apply and recovery.

Exit the session normally and use `voodoo undo` for recovery. Preserve the journal and any `.orig.bak` files until recovery succeeds. A failed integrity check may require manual inspection. Undo cannot retract data transmitted to another service or reverse arbitrary actions performed by page code.

## Reporting issues

Stop the affected gateway or session. Remove access to shared secrets. Recreate compromised sessions and rotate any reused relay server secret. Collect the version, affected command, minimal reproduction and a reviewed `doctor --out report.json` bundle. Diagnostics mask common credentials, but custom fields, console text, graph snapshots, native window titles, binary captures and replay tapes may still contain private data. Replay stores response bytes from explicit `127.0.0.1` requests. Use synthetic data and restrict access to capture files.

Contact the repository maintainer privately. Include a sanitized reproduction and the affected versions. Do not post live credentials, profile files, recovery records or private documents in public issues.
