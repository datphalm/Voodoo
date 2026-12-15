"""Play the client side of the agent handshake using a disposable lamp."""
import json
import subprocess

from common import HERE, session

server = json.loads((HERE / "mcp.json").read_text(encoding="utf-8"))["mcpServers"]["voodoo"]
requests = [
    {"id": 1, "method": "initialize", "params": {
        "protocolVersion": "2025-03-26", "capabilities": {},
        "clientInfo": {"name": "lamp-check", "version": "1"}}},
    {"method": "notifications/initialized"},
    {"id": 2, "method": "tools/list"},
    {"id": 3, "method": "tools/call", "params": {"name": "inspect_vdp", "arguments": {}}},
]
wire = "".join(json.dumps({"jsonrpc": "2.0", **request}) + "\n" for request in requests)
with session() as v:
    v.connect()
    # Use the just-built binary in place of the command on the agent's PATH.
    if server["command"] != "voodoo" or server["args"] != ["mcp"]:
        raise RuntimeError("Unexpected MCP configuration")
    output = subprocess.check_output([v.cli, *server["args"]], input=wire.encode(),
                                     cwd=v.dir, env=v.env, timeout=30)
    replies = [json.loads(line) for line in output.splitlines()]
    if [r["id"] for r in replies] != [1, 2, 3]:
        raise RuntimeError("Unexpected MCP response sequence")
    hello, catalog, call = (r["result"] for r in replies)
    if hello["serverInfo"]["name"] != "voodoo" or "inspect_vdp" not in {t["name"] for t in catalog["tools"]}:
        raise RuntimeError("Missing MCP server or tool")
    if call.get("isError") or json.loads(call["content"][0]["text"])[0]["driver"] != "demo":
        raise RuntimeError("inspect_vdp did not return the connected driver")
    print(f"Connected to Voodoo {hello['serverInfo']['version']}. inspect_vdp found demo.")
    v.run("vdp", "disconnect", "demo")
