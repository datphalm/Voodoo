# Trust boundaries

Use a dedicated test account or profile. Treat the executable, MCP client, local packages and external drivers as trusted code. An MCP client can evaluate JavaScript and change a running app. A VDP executable runs with the Windows user's privileges.

## Access

- CDP, Sidecar, Studio, Expose and Replay listen on loopback. Keep debugging ports private. Sidecar uses separate control and page credentials. Restrict access to `%LOCALAPPDATA%\voodoo`, which holds session metadata, tokens, cached packages and profiles.
- Studio requires a bearer token for runtime data and a single-use ticket for its event socket. Use the URL from `studio start`. Keep the token out of URLs, logs and screenshots.
- Expose accepts bearer-authenticated calls. Declare exact browser origins, selectors, actions and event topics. Without selectors, graph access is denied. Read the authenticated `/openapi.json` schema for routes. `expose status --credentials` returns a live secret.
- Relay binds to loopback by default. Off-host listeners require `--cert` and `--key`. Off-host clients require `wss://` and public destinations. Share the six-character room code and scoped room token only with intended peers. Pass that token to `relay join` through `VOODOO_RELAY_TOKEN`. Never distribute the server secret.

## Package review

Schema 3 checks host-managed capabilities such as `dom`, `graph`, `bus`, `state`, `room`, `relay`, `layer`, `vdp` and `net:<host>`. A JavaScript entry still runs in the target page and can use its own APIs. Review source, requested hosts and executable paths before applying a package. A matching lock verifies contents against the supplied hashes. Verify the source of the lock separately.

Replay records explicit `127.0.0.1` HTTP or WebSocket requests. Tapes retain response bytes and can include sensitive data. Restrict tape files and use synthetic test data. Treat graph snapshots, native window names and binary captures as private.

## Reporting issues

Stop the affected gateway or session. Collect the version, affected command, minimal reproduction and a reviewed `doctor --out report.json` bundle. Remove personal information and credentials before sharing privately with the repository maintainer.
