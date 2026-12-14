package clone

import (
	"os/exec"
	"strings"
	"testing"
)

func TestCloneCapabilityTransport(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node not installed")
	}
	js := `
const assert = require("node:assert/strict");
const items = {};
const element = id => items[id] ||= {addEventListener(event,handler){this[event]=handler;}};
global.document = {getElementById:element};
global.location = {protocol:"file:"};
const token = "b".repeat(64);
let calls=0, sockets=0;
global.sessionStorage = {
  getItem(){return null}, removeItem(){},
  setItem(key,value){assert.ok(!value.includes(token));}
};
global.fetch = async (url,options) => {
  calls++;
  assert.equal(options.headers["X-Voodoo-Token"],token);
  assert.equal(options.redirect,"error");
  assert.equal(url,"http://127.0.0.1:1234/api/status");
  return {ok:true,json:async()=>({})};
};
global.WebSocket = class {
  constructor(url, protocols) {
    sockets++;
    assert.ok(!url.includes(token));
    assert.deepEqual(protocols, ["voodoo.v1","token."+token]);
  }
  addEventListener() {}
};
(async()=>{
  await ` + cloneAppJS + `;
  items["sc-token"].value = token;
  for(const url of ["http://untrusted.test:1234","http://127.0.0.1:1234@untrusted.test","http://127.0.0.1:77777"]) {
    items["sc-url"].value = url;
    await items["sc-connect"].click();
  }
  assert.equal(calls,0);
  items["sc-url"].value = "http://127.0.0.1:1234";
  await items["sc-connect"].click();
  assert.equal(calls,1);
  assert.equal(sockets,1);
  assert.match(items["sc-status"].textContent,/^connected/);
})().catch(err=>{console.error(err);process.exitCode=1;});
`
	cmd := exec.CommandContext(t.Context(), node)
	cmd.Stdin = strings.NewReader(js)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("clone transport: %v %s", err, out)
	}
}
