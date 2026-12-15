# Local Voodoo examples

Run these commands from the checkout root with Go 1.27 and Python 3.10+. On Windows use `python` for `python3`. The TypeScript example also needs Node 24+. Each script uses only the Python standard library, builds the CLI and starts a private Sidecar in a temporary profile. It stops its own Sidecar and removes the profile when finished. A cold Go cache can add time to the first run.

If you already built this checkout, set `VOODOO_EXAMPLE_CLI` to the full path of that executable to skip the CLI build. The [shared setup](common.py) keeps the developer's build cache outside the disposable profile.

## 1. Verify a declarative change

```sh
python3 -B examples/quickstart/wish.py
```

[The wish](lamp.json) selects the single VDP switch and checks that its power is off at compile time. [The script](wish.py) calls `wish compile` to write `mod.toml` and `voodoo.lock`, prints the rule and calls `wish verify` against the live Python lamp. The lamp ends at `false`, revision 2. One revision came from the write and one from its rollback.

`voodoo verify` checks package integrity offline. **`voodoo wish verify` executes the rule.** Use the in-memory lamp first. A published message cannot be taken back.

## 2. Wire an agent over MCP

```sh
python3 -B examples/quickstart/mcp.py
```

[The client](mcp.py) uses the argument list in [mcp.json](mcp.json). It starts `voodoo mcp`, completes `initialize` and `tools/list`, then calls `inspect_vdp`. Expect `inspect_vdp found demo`. The check runs without an account, API key or model call.

For Codex, install the CLI with `go install ./cmd/voodoo`, put it on the agent's PATH, and merge [config.toml](config.toml) into your Codex configuration. Run `codex mcp get voodoo` to confirm the stdio command. For JSON clients, merge the `voodoo` entry from [mcp.json](mcp.json). Restart the client and ask it to call `inspect_vdp` with `{}` and report only the driver names. An empty list is expected when your normal profile has no connected drivers. See the [MCP recipes](../../docs/MCP_RECIPES.md) for scoped requests.

## 3. Reproduce a change with trace, diff and replay

```sh
python3 -B examples/quickstart/debug.py
```

[The script](debug.py) records `GET /lamp` from a disposable HTTP server on `127.0.0.1`, shuts down the origin and serves the tape on another automatic loopback endpoint. It reads the replayed Boolean, starts a trace and captures the lamp cell before and after a conditional write.

Look for `graph.write` in the trace and the `false -> true` VDP diff. Replay supplies the HTTP response. The script explicitly writes that value to the graph. Use only test data because tapes can contain response bodies.

## 4. Swap driver languages

```sh
python3 -B examples/quickstart/vdp.py
```

[The runner](vdp.py) connects the [Go demo](../drivers/demo/), [Python driver](../../sdk/vdp/python/example_driver.py) and [compiled TypeScript driver](../../sdk/vdp/ts/example_driver.js) one at a time. Each returns six capabilities, exposes `demo/lamp`, and accepts the same write from revision 0 to 1. To run a single implementation, append `go`, `python` or `typescript`.

To run the same commands by hand, see [Writing a driver](../../docs/WRITING_A_DRIVER.md). To repeat all five examples as tests, use `go test -count=1 ./examples/quickstart`. Set `VOODOO_SDK_REQUIRED=1` to require all runtimes.

## 5. Record on Python and replay on Go

```sh
python3 -B examples/quickstart/portable.py
```

[The example](portable.py) records a specific write with a replay hint. It disconnects the Python driver, compiles the action without a live target and verifies the package lock. The Go driver exposes the same `demo/lamp` node and writable `power` cell. Here `wish verify` runs the write on that driver, reads the result, rolls back and checks the restored value. The final read should report `false (revision 2)`. Both drivers are examples. Replay requires a compatible target.
