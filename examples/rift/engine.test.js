"use strict";

// Exercise the Go adapter used by the offline page, with no browser or Blender.
const test = require("node:test");
const assert = require("node:assert/strict");
const {execFileSync, spawnSync} = require("node:child_process");
const {mkdtempSync, readFileSync, rmdirSync, unlinkSync, existsSync} = require("node:fs");
const {tmpdir} = require("node:os");
const {join} = require("node:path");

test("the Rift adapter reads both live tips and merges only compatible edits", async t => {
  const env = spawnSync("go", ["env", "GOROOT"], {cwd:__dirname, encoding:"utf8"});
  if (env.error?.code==="ENOENT" && !process.env.VOODOO_SDK_REQUIRED) {
    return t.skip("Go is required to compile Rift");
  }
  assert.equal(env.status,0,String(env.error || env.stderr));
  const folder=mkdtempSync(join(tmpdir(),"voodoo-rift-test-"));
  const binary=join(folder,"rift.wasm");
  t.after(()=>{
    if (existsSync(binary)) unlinkSync(binary);
    rmdirSync(folder);
  });
  execFileSync("go", ["build","-mod=readonly","-trimpath","-buildvcs=false","-o",binary,"."], {
    cwd:__dirname, env:{...process.env,GOOS:"js",GOARCH:"wasm",CGO_ENABLED:"0"}
  });
  require(join(env.stdout.trim(),"lib","wasm","wasm_exec.js"));
  const go=new Go();
  const {instance}=await WebAssembly.instantiate(readFileSync(binary),go.importObject);
  go.run(instance);
  const call=(op,arg="")=>JSON.parse(globalThis.riftCommand(op,String(arg)));
  const active=s=>s.branches.find(b=>b.current);
  const before=call("list");
  assert.equal(before.current,"fusion");
  assert.deepEqual(before.scene,{angle:0,night:true});
  assert.deepEqual(call("preview","orbit"),{angle:360,night:false});
  assert.equal(call("preview","absent"),null);
  assert.deepEqual(call("list"),before);

  const merged=call("merge","orbit");
  assert.deepEqual(merged.scene,{angle:360,night:true});
  assert.deepEqual(active(merged).parents,[active(before).head,before.branches.find(b=>b.name==="orbit").head]);
  assert.deepEqual(call("merge","orbit"),merged);
  assert.deepEqual(call("rewind"),before);
  const opposite=call("checkout","opposite");
  assert.equal(call("merge","orbit").conflict,true);
  assert.deepEqual(call("list"),opposite);
  assert.ok(call("angle","361").error);
  assert.deepEqual(call("list"),opposite);

  call("checkout","main");
  const branch=call("fork").current;
  call("angle","53");
  call("checkout","main");
  call("fork");
  call("light");
  assert.deepEqual(call("preview",branch),{angle:53,night:false});
  assert.deepEqual(call("merge",branch).scene,{angle:53,night:true});
  assert.deepEqual(call("reset"),before);
});
