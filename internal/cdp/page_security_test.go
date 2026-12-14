package cdp

import (
	"os/exec"
	"strings"
	"testing"
)

func TestPageCapabilityTransport(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node not installed")
	}
	js := `
const assert = require("node:assert/strict");
const sockets = [];
global.window = global.top = global;
global.document = {readyState:"complete"};
const token = "a".repeat(64);
global.WebSocket = class {
  constructor(url, protocols) {
    assert.ok(!url.includes(token));
    assert.deepEqual(protocols, ["voodoo.v1", "token."+token]);
    sockets.push(this);
    this.readyState = 0;
  }
  addEventListener() {}
  close() { this.closed = true; }
};
global.fetch = async (url, options) => {
  assert.equal(options.headers["X-Voodoo-Token"], token);
  assert.equal(options.redirect, "error");
  assert.equal(options.credentials, "omit");
  return {ok:true, json: async () => ({})};
};
const run = ` + payloadJS + `;
(async () => {
  const cfg = {app:"qa", sidecar:{url:"http://127.0.0.1:1234", token}};
  const mod = async api => {
    assert.equal(api.sidecar.token, token);
    assert.ok(!JSON.stringify(api.sidecar).includes(token));
    assert.ok(!JSON.stringify(window.__voodoo.sidecar).includes(token));
    api.room("demo");
    api.bus.emit("sample",1);
    await api.state.save("slot",1);
  };
  const result = await run("r","m",mod,cfg);
  assert.equal(result.ok,true,result.error);
  assert.equal((await run("r","m",mod,cfg)).dedup,true);
  assert.equal(sockets.length,2);
  window.__voodoo.teardown();
  assert.ok(sockets.every(s=>s.closed));
})().catch(err => { console.error(err); process.exitCode=1; });
`
	cmd := exec.CommandContext(t.Context(), node)
	cmd.Stdin = strings.NewReader(js)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("page transport: %v %s", err, out)
	}
}
